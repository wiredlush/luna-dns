package engine

import (
	"fmt"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func TestMixedUDP(t *testing.T) {
	for _, bind := range []string{"127.0.0.1:0", "0.0.0.0:0", "[::1]:0"} {
		t.Run(bind, func(t *testing.T) {
			e, err := NewEngine(&config.Config{Addr: bind, Network: "udp", Hosts: []config.Host{{Host: "local.example", IP: "192.0.2.1"}}})
			if err != nil {
				t.Fatal(err)
			}
			e.SetBlocklist([]string{"*.ads.example"})
			const clients = 12
			const rounds = 24
			observations := make(chan QueryObservation, clients*rounds)
			e.SetQueryObserver(func(o QueryObservation) { observations <- o })
			if err = e.StartBackground(); err != nil {
				if bind == "[::1]:0" {
					t.Skip(err)
				}
				t.Fatal(err)
			}
			addr, _ := e.ListenAddress()
			targets := []string{addr}
			if bind == "0.0.0.0:0" {
				host, port, _ := net.SplitHostPort(addr)
				targets[0] = "127.0.0.1:" + port
				if runtime.GOOS == "linux" {
					targets = append(targets, "127.0.0.2:"+port)
					if host == "::" {
						targets = append(targets, net.JoinHostPort("::1", port))
					}
				}
			}
			var wg sync.WaitGroup
			for i := range clients {
				wg.Go(func() {
					client := dns.Client{Net: "udp", Timeout: 2 * time.Second}
					conn, err := client.Dial(targets[i%len(targets)])
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					for j := range rounds {
						name := fmt.Sprintf("%d-%d.ads.example.", i, j)
						typ := uint16(dns.TypeA)
						expected := "0.0.0.0"
						switch j % 4 {
						case 0:
							name = "LoCaL.Example."
							expected = "192.0.2.1"
						case 1:
							typ = dns.TypeAAAA
							expected = "::"
						case 2:
							name = "miss.example."
							expected = ""
						}
						q := new(dns.Msg).SetQuestion(name, typ)
						if j%4 == 3 {
							q.SetEdns0(1232, true)
						}
						q.Id = uint16(i*rounds + j)
						m, _, err := client.ExchangeWithConn(q, conn)
						if err != nil || m.Id != q.Id || len(m.Question) != 1 || m.Question[0] != q.Question[0] {
							t.Errorf("question mismatch %v %v", m, err)
							return
						}
						if expected == "" {
							if m.Rcode != dns.RcodeServerFailure {
								t.Error(m)
							}
							continue
						}
						if len(m.Answer) != 1 || m.Rcode != 0 {
							t.Error(m)
							return
						}
						var ip net.IP
						switch rr := m.Answer[0].(type) {
						case *dns.A:
							ip = rr.A
						case *dns.AAAA:
							ip = rr.AAAA
						}
						if ip.String() != expected {
							t.Error(m)
							return
						}
					}
				})
			}
			wg.Wait()
			if err = e.Stop(); err != nil {
				t.Fatal(err)
			}
			if len(observations) != cap(observations) {
				t.Fatal("missing observations", len(observations))
			}
			stats := e.Stats()
			if stats.TotalQueries != clients*rounds || stats.CustomQueries != clients*rounds/4 || stats.BlockedQueries != clients*rounds/2 || stats.CacheMisses != clients*rounds/4 {
				t.Fatal(stats)
			}
			close(observations)
			for o := range observations {
				if o.Client == "" || o.Domain == "" || o.Outcome == "" || o.Source == "" {
					t.Fatal(o)
				}
			}
		})
	}
}
