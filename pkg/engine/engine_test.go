package engine

import (
	"net"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

type testResponseWriter struct {
	outMessage *dns.Msg
}

func (w *testResponseWriter) LocalAddr() net.Addr {
	return &net.UDPAddr{}
}

func (w *testResponseWriter) RemoteAddr() net.Addr {
	return &net.UDPAddr{}
}

func (w *testResponseWriter) WriteMsg(m *dns.Msg) error {
	w.outMessage = m.Copy()
	return nil
}

func (w *testResponseWriter) Write([]byte) (int, error) {
	return 0, nil
}

func (w *testResponseWriter) Close() error {
	return nil
}

func TestNewEngine(t *testing.T) {
	_, err := NewEngine(&config.Config{
		Hosts: []config.Host{
			{
				Host: "google.com",
				IP:   "127.0.0.1",
			},
		},
	})
	if err != nil {
		t.Fatal()
	}

	_, err = NewEngine(&config.Config{
		Hosts: []config.Host{
			{
				Host: "x",
			},
		},
	})
	if err == nil {
		t.Fatal()
	}
}

func TestEngineStart(t *testing.T) {
	e, _ := NewEngine(&config.Config{Addr: "127.0.0.1:0", Network: "tcp"})
	done := make(chan error, 1)
	go func() { done <- e.Start() }()
	timeout := time.After(3 * time.Second)
	for !e.Running() {
		select {
		case err := <-done:
			t.Fatal(err)
		case <-timeout:
			t.Fatal("listener did not start")
		default:
			runtime.Gosched()
		}
	}
	addr, network := e.ListenAddress()
	conn, err := net.Dial(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if err = e.Stop(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestEngineStopNotRunning(t *testing.T) {
	e, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
	})

	err := e.Stop()
	if err == nil {
		t.Fatal("Expected error when stopping a non-running engine")
	}
}

func TestEngineStartAlreadyRunning(t *testing.T) {
	e := newTestEngine()
	if err := e.StartBackground(); err != nil {
		t.Fatal(err)
	}
	defer e.Stop()
	if err := e.Start(); err == nil {
		t.Fatal("duplicate start succeeded")
	}
}

func TestEngineRestart(t *testing.T) {
	e, _ := NewEngine(&config.Config{Addr: "127.0.0.1:0", Network: "tcp"})
	for range 3 {
		if err := e.StartBackground(); err != nil {
			t.Fatal(err)
		}
		addr, network := e.ListenAddress()
		conn, err := net.Dial(network, addr)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		var wg sync.WaitGroup
		var successes atomic.Int32
		for range 4 {
			wg.Go(func() {
				e.Running()
				e.Uptime()
				if e.Stop() == nil {
					successes.Add(1)
				}
			})
		}
		wg.Wait()
		if successes.Load() != 1 || e.Running() {
			t.Fatal("invalid concurrent stop")
		}
	}
}

func TestHandler(t *testing.T) {
	engine, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
		Hosts: []config.Host{
			{
				Host: "google.com",
				IP:   "127.0.0.1",
			},
		},
	})

	testW := testResponseWriter{}
	engine.handler(&testW, &dns.Msg{
		MsgHdr: dns.MsgHdr{
			Opcode: dns.OpcodeQuery,
		},
		Question: []dns.Question{{
			Name:  "google.com.",
			Qtype: dns.TypeA, Qclass: dns.ClassINET,
		}},
	})

	response, ok := testW.outMessage.Answer[0].(*dns.A)
	if !ok || response.Hdr.Name != "google.com." || !response.A.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatal(testW.outMessage)
	}
}

func TestFormatMessage(t *testing.T) {
	originalHeader := dns.MsgHdr{
		Id:       100,
		Response: false,
		Opcode:   500,
	}
	original := dns.Msg{
		MsgHdr: originalHeader,
	}

	out := formatMessage(&original)
	if reflect.DeepEqual(originalHeader, out.MsgHdr) {
		t.Fail()
	}
}

func TestEngineBuildForwardChain(t *testing.T) {
	dns := []config.DNS{
		{Addr: "1.1.1.1:53", Network: "udp"},
		{Addr: "2.2.2.2:53", Network: "udp"},
		{Addr: "3.3.3.3:53", Network: "udp"},
	}
	engine := &Engine{dns: dns}

	engine.forwardIndex = 1
	expectedChain := []config.DNS{
		{Addr: "2.2.2.2:53", Network: "udp"},
		{Addr: "3.3.3.3:53", Network: "udp"},
		{Addr: "1.1.1.1:53", Network: "udp"},
	}
	actualChain := engine.buildForwardChain()
	if !reflect.DeepEqual(actualChain, expectedChain) {
		t.Errorf("Test case 1 failed. Expected %v, but got %v",
			expectedChain, actualChain)
	}

	engine.forwardIndex = len(dns)
	expectedChain = dns
	actualChain = engine.buildForwardChain()
	if !reflect.DeepEqual(actualChain, expectedChain) {
		t.Errorf("Test case 2 failed. Expected %v, but got %v",
			expectedChain, actualChain)
	}

	engine.forwardIndex = len(dns) + 1
	expectedChain = dns
	actualChain = engine.buildForwardChain()
	if !reflect.DeepEqual(actualChain, expectedChain) {
		t.Errorf("Test case 3 failed. Expected %v, but got %v",
			expectedChain, actualChain)
	}
}

func newTestEngine() *Engine {
	e, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
		DNS: []config.DNS{
			{Addr: "8.8.8.8:53", Network: "udp"},
		},
	})
	return e
}

func TestNewEngineDefaultCacheTTL(t *testing.T) {
	e, err := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.cache == nil {
		t.Fatal("Expected cache to be initialized")
	}
}

func TestNewEngineCustomCacheTTL(t *testing.T) {
	e, err := NewEngine(&config.Config{
		Addr:     "127.0.0.1:0",
		Network:  "udp",
		CacheTTL: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.cache == nil {
		t.Fatal("Expected cache to be initialized")
	}
}

func TestRunningFalseWhenNotStarted(t *testing.T) {
	e := newTestEngine()
	if e.Running() {
		t.Fatal("Expected Running() to be false before start")
	}
}

func TestRunningTrueWhenStarted(t *testing.T) {
	e, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
	})
	if err := e.StartBackground(); err != nil {
		t.Fatal(err)
	}
	defer e.Stop()

	if !e.Running() {
		t.Fatal("Expected Running() to be true after start")
	}
}

func TestStartBackgroundSuccess(t *testing.T) {
	e, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
	})
	if err := e.StartBackground(); err != nil {
		t.Fatalf("StartBackground failed: %v", err)
	}
	defer e.Stop()

	if !e.Running() {
		t.Fatal("Expected engine to be running")
	}
}

func TestStartBackgroundAlreadyRunning(t *testing.T) {
	e, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
	})
	if err := e.StartBackground(); err != nil {
		t.Fatal(err)
	}
	defer e.Stop()

	err := e.StartBackground()
	if err == nil {
		t.Fatal("Expected error when starting already running engine")
	}
}

func TestStartBackgroundBindError(t *testing.T) {
	e1, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
	})
	if err := e1.StartBackground(); err != nil {
		t.Fatal(err)
	}
	defer e1.Stop()

	addr, _ := e1.ListenAddress()
	e2, _ := NewEngine(&config.Config{
		Addr:    addr,
		Network: "udp",
	})
	for range 10 {
		err := e2.StartBackground()
		if err == nil {
			t.Fatal("Expected bind error on same port")
		}
		if e2.Running() {
			t.Fatal("Engine should not be running after bind failure")
		}
	}
	if err := e1.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := e2.StartBackground(); err != nil {
		t.Fatal(err)
	}
	e2.Stop()
}

func TestStopSuccess(t *testing.T) {
	e, _ := NewEngine(&config.Config{
		Addr:    "127.0.0.1:0",
		Network: "udp",
	})
	if err := e.StartBackground(); err != nil {
		t.Fatal(err)
	}

	if err := e.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if e.Running() {
		t.Fatal("Expected engine to not be running after stop")
	}
}

func TestSetForwardersAddAndRemove(t *testing.T) {
	e := newTestEngine()

	initial := []config.DNS{
		{Addr: "8.8.8.8:53", Network: "udp"},
		{Addr: "8.8.4.4:53", Network: "udp"},
	}
	e.SetForwarders(initial)

	if len(e.dns) != 2 {
		t.Fatalf("Expected 2 forwarders, got %d", len(e.dns))
	}

	updated := []config.DNS{
		{Addr: "1.1.1.1:53", Network: "udp"},
	}
	e.SetForwarders(updated)

	if len(e.dns) != 1 {
		t.Fatalf("Expected 1 forwarder, got %d", len(e.dns))
	}
	if e.dns[0].Addr != "1.1.1.1:53" {
		t.Fatalf("Expected 1.1.1.1:53, got %s", e.dns[0].Addr)
	}
	if e.forwardIndex != 0 {
		t.Fatal("Expected forwardIndex to be reset to 0")
	}
}

func TestSetForwardersEmpty(t *testing.T) {
	e := newTestEngine()
	e.dns = []config.DNS{{Addr: "8.8.8.8:53", Network: "udp"}}

	e.SetForwarders(nil)

	if len(e.dns) != 0 {
		t.Fatalf("Expected 0 forwarders, got %d", len(e.dns))
	}
}

func TestSetHostsValid(t *testing.T) {
	e := newTestEngine()

	e.SetHosts([]config.Host{
		{Host: "test.com", IP: "10.0.0.1"},
		{Host: "*.example.com", IP: "10.0.0.2"},
	})

	ip, err := e.hostTree.Search("test.com")
	if err != nil || ip != "10.0.0.1" {
		t.Errorf("Expected test.com -> 10.0.0.1, got %s", ip)
	}

	ip, err = e.hostTree.Search("sub.example.com")
	if err != nil || ip != "10.0.0.2" {
		t.Errorf("Expected sub.example.com -> 10.0.0.2, got %s", ip)
	}
}

func TestSetHostsWithInvalidEntry(t *testing.T) {
	e := newTestEngine()

	e.SetHosts([]config.Host{
		{Host: "valid.com", IP: "10.0.0.1"},
		{Host: "x", IP: "10.0.0.2"},
	})

	ip, err := e.hostTree.Search("valid.com")
	if err != nil || ip != "10.0.0.1" {
		t.Errorf("Expected valid.com -> 10.0.0.1, got %s", ip)
	}
}

func TestSetHostsReplacesTree(t *testing.T) {
	e := newTestEngine()

	e.SetHosts([]config.Host{{Host: "first.com", IP: "1.1.1.1"}})
	e.SetHosts([]config.Host{{Host: "second.com", IP: "2.2.2.2"}})

	ip, _ := e.hostTree.Search("first.com")
	if ip != "" {
		t.Error("Expected first.com to be gone after replacement")
	}
	ip, _ = e.hostTree.Search("second.com")
	if ip != "2.2.2.2" {
		t.Errorf("Expected second.com -> 2.2.2.2, got %s", ip)
	}
}

func TestSetBlocklistValid(t *testing.T) {
	e := newTestEngine()

	e.SetBlocklist([]string{"ads.com", "tracker.net", "*.spam.org"})

	ip, _ := e.blocklistTree.Search("ads.com")
	if ip != "0.0.0.0" {
		t.Errorf("Expected ads.com -> 0.0.0.0, got %s", ip)
	}
	ip, _ = e.blocklistTree.Search("tracker.net")
	if ip != "0.0.0.0" {
		t.Errorf("Expected tracker.net -> 0.0.0.0, got %s", ip)
	}
	ip, _ = e.blocklistTree.Search("sub.spam.org")
	if ip != "0.0.0.0" {
		t.Errorf("Expected sub.spam.org -> 0.0.0.0 via wildcard, got %s", ip)
	}
}

func TestSetBlocklistSkipsInvalid(t *testing.T) {
	e := newTestEngine()

	e.SetBlocklist([]string{"valid.com", "x", "also-valid.net"})

	ip, _ := e.blocklistTree.Search("valid.com")
	if ip != "0.0.0.0" {
		t.Errorf("Expected valid.com blocked, got %s", ip)
	}
	ip, _ = e.blocklistTree.Search("also-valid.net")
	if ip != "0.0.0.0" {
		t.Errorf("Expected also-valid.net blocked, got %s", ip)
	}
}

func TestSetBlocklistReplacesTree(t *testing.T) {
	e := newTestEngine()

	e.SetBlocklist([]string{"first.com"})
	e.SetBlocklist([]string{"second.com"})

	ip, _ := e.blocklistTree.Search("first.com")
	if ip != "" {
		t.Error("Expected first.com to be gone after replacement")
	}
	ip, _ = e.blocklistTree.Search("second.com")
	if ip != "0.0.0.0" {
		t.Errorf("Expected second.com -> 0.0.0.0, got %s", ip)
	}
}

func TestSetBlocklistEmpty(t *testing.T) {
	e := newTestEngine()
	e.SetBlocklist([]string{"ads.com"})
	e.SetBlocklist(nil)

	ip, _ := e.blocklistTree.Search("ads.com")
	if ip != "" {
		t.Error("Expected empty blocklist after setting nil")
	}
}

func addressRecord(name, ip string) *dns.A {
	return &dns.A{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 3600}, A: net.ParseIP(ip).To4()}
}
