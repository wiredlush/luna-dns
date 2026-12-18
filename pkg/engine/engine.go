package engine

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wiredlush/luna-dns/pkg/cache"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/entry"
	"github.com/wiredlush/luna-dns/pkg/tree"
)

type Engine struct {
	wireNames     wireNameTable
	wireRules     [256]atomic.Pointer[wireRule]
	ruleRevision  atomic.Uint64
	hostMu        sync.RWMutex
	hostTree      *tree.Tree
	blocklistMu   sync.RWMutex
	blocklistTree *tree.Tree
	cache         *cache.Cache
	addr          string
	network       string
	dnsMu         sync.RWMutex
	dns           []config.DNS
	forwardIndex  int
	revision      atomic.Uint64
	life          sync.Mutex
	run           *serverRun
	options       config.Options
	flightsMu     sync.Mutex
	flights       map[cache.Key]*flight
	pool          upstreamPool
	stats         Stats
	observeQuery  func(QueryObservation)
}

func NewEngine(config *config.Config) (*Engine, error) {
	options := config.Options
	options.Defaults()
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if config.CacheTTL < 0 || config.CacheTTL > 4294967295 {
		return nil, fmt.Errorf("invalid cache TTL")
	}
	hosts := tree.NewTree()
	for _, host := range config.Hosts {
		if !hosts.Add(host.Host, host.IP) {
			return nil, fmt.Errorf("invalid host: %s", host.Host)
		}
	}

	cacheTTL := config.CacheTTL
	if cacheTTL == 0 {
		cacheTTL = 14400
	}

	responses := cache.WithCapacity(time.Duration(cacheTTL)*time.Second, options.CacheCapacity)
	responses.SetStaleTTL(time.Duration(options.StaleTTL) * time.Second)
	return &Engine{
		hostTree:      hosts,
		blocklistTree: tree.NewTree(),
		cache:         responses,
		addr:          config.Addr,
		network:       config.Network,
		dns:           slices.Clone(config.DNS),
		options:       options,
		flights:       make(map[cache.Key]*flight),
		forwardIndex:  0,
	}, nil
}

func (e *Engine) Stats() StatsSnapshot {
	return e.stats.Snapshot()
}

func (e *Engine) CacheSize() int { return e.cache.Len() }

type serverRun struct {
	refreshSlots chan struct{}
	refreshes    sync.WaitGroup
	server       *dns.Server
	started      time.Time
	done         chan struct{}
	err          error
	stopping     bool
}

func (e *Engine) Uptime() time.Duration {
	e.life.Lock()
	defer e.life.Unlock()
	if e.run == nil || e.run.started.IsZero() {
		return 0
	}
	return time.Since(e.run.started)
}

func (e *Engine) Running() bool {
	e.life.Lock()
	defer e.life.Unlock()
	return e.run != nil && !e.run.started.IsZero() && !e.run.stopping
}

func (e *Engine) Start() error {
	r, err := e.start()
	if err != nil {
		return err
	}
	<-r.done
	return r.err
}

func (e *Engine) StartBackground() error {
	_, err := e.start()
	return err
}

func (e *Engine) start() (*serverRun, error) {
	e.life.Lock()
	if e.run != nil {
		e.life.Unlock()
		return nil, fmt.Errorf("engine is already running")
	}
	ready := make(chan struct{})
	r := &serverRun{refreshSlots: make(chan struct{}, 4), done: make(chan struct{})}
	r.server = &dns.Server{Addr: e.addr, Net: e.network, Handler: dns.HandlerFunc(e.handler), NotifyStartedFunc: func() { close(ready) }}
	e.run = r
	e.life.Unlock()
	go func() {
		result := make(chan error, 1)
		go func() { result <- e.serve(r.server) }()
		select {
		case r.err = <-result:
		case <-ready:
			ctx, cancel := context.WithCancel(context.Background())
			stopped := make(chan struct{})
			go func() { e.cache.Run(ctx); close(stopped) }()
			r.err = <-result
			cancel()
			<-stopped
		}
		e.life.Lock()
		r.stopping = true
		e.life.Unlock()
		r.refreshes.Wait()
		e.pool.reset()
		e.life.Lock()
		e.run = nil
		close(r.done)
		e.life.Unlock()
	}()
	select {
	case <-r.done:
		return nil, r.err
	case <-ready:
		e.life.Lock()
		if e.run != r {
			e.life.Unlock()
			return nil, fmt.Errorf("listener exited during startup")
		}
		r.started = time.Now()
		e.life.Unlock()
		log.Printf("Listening on %s (%s)", e.addr, e.network)
		return r, nil
	}
}

func (e *Engine) SetForwarders(forwarders []config.DNS) {
	e.dnsMu.Lock()
	defer e.dnsMu.Unlock()

	old := make(map[string]bool, len(e.dns))
	for _, d := range e.dns {
		old[d.Addr+"|"+d.Network] = true
	}
	new := make(map[string]bool, len(forwarders))
	for _, d := range forwarders {
		new[d.Addr+"|"+d.Network] = true
	}

	for _, d := range forwarders {
		if !old[d.Addr+"|"+d.Network] {
			log.Printf("Forwarder added: %s (%s)", d.Addr, d.Network)
		}
	}
	for _, d := range e.dns {
		if !new[d.Addr+"|"+d.Network] {
			log.Printf("Forwarder removed: %s (%s)", d.Addr, d.Network)
		}
	}

	e.pool.reset()
	e.dns = slices.Clone(forwarders)
	e.revision.Add(1)
	e.forwardIndex = 0
}

func (e *Engine) SetHosts(hosts []config.Host) {
	newTree := tree.NewTree()
	for _, h := range hosts {
		if !newTree.Add(h.Host, h.IP) {
			log.Printf("Invalid host entry %s -> %s", h.Host, h.IP)
		}
	}

	e.hostMu.Lock()
	e.hostTree = newTree
	e.ruleRevision.Add(1)
	e.hostMu.Unlock()

	log.Printf("DNS records updated: %d entries", len(hosts))
}

func (e *Engine) AddHostEntry(host, ip string) {
	ent, err := entry.NewEntry(host, ip)
	if err != nil {
		return
	}

	e.hostMu.Lock()
	e.hostTree.Insert(ent)
	e.ruleRevision.Add(1)
	e.hostMu.Unlock()
	log.Printf("DNS record inserted: %s -> %s", host, ip)
}

func (e *Engine) RemoveHostEntry(host string) {
	e.hostMu.Lock()
	e.hostTree.Delete(host)
	e.ruleRevision.Add(1)
	e.hostMu.Unlock()
	log.Printf("DNS record removed: %s", host)
}

func (e *Engine) SetBlocklist(domains []string) {
	newTree := tree.NewTree()
	for _, d := range domains {
		newTree.Add(d, "0.0.0.0")
	}

	e.blocklistMu.Lock()
	e.blocklistTree = newTree
	e.ruleRevision.Add(1)
	e.blocklistMu.Unlock()

	log.Printf("Blocklist updated: %d entries", len(domains))
}

func (e *Engine) AddBlocklistEntry(domain string) {
	ent, err := entry.NewEntry(domain, "0.0.0.0")
	if err != nil {
		return
	}
	e.blocklistMu.Lock()
	e.blocklistTree.Insert(ent)
	e.ruleRevision.Add(1)
	e.blocklistMu.Unlock()
	log.Printf("Blocklist entry inserted: %s", domain)
}

func (e *Engine) RemoveBlocklistEntry(domain string) {
	e.blocklistMu.Lock()
	e.blocklistTree.Delete(domain)
	e.ruleRevision.Add(1)
	e.blocklistMu.Unlock()
	log.Printf("Blocklist entry removed: %s", domain)
}

func (e *Engine) NewBlocklistBuilder() *BlocklistBuilder {
	return &BlocklistBuilder{engine: e, tree: tree.NewTree()}
}

type BlocklistBuilder struct {
	engine *Engine
	tree   *tree.Tree
	count  int
}

func (b *BlocklistBuilder) Add(domains []string) {
	for _, d := range domains {
		if b.tree.Add(d, "0.0.0.0") {
			b.count++
		}
	}
}

func (b *BlocklistBuilder) Apply() {
	b.engine.blocklistMu.Lock()
	b.engine.blocklistTree = b.tree
	b.engine.ruleRevision.Add(1)
	b.engine.blocklistMu.Unlock()

	log.Printf("Blocklist updated: %d entries", b.count)
}

func (e *Engine) Stop() error {
	e.life.Lock()
	r := e.run
	if r == nil || r.started.IsZero() || r.stopping {
		e.life.Unlock()
		return fmt.Errorf("engine is not running")
	}
	r.stopping = true
	e.life.Unlock()
	err := r.server.ShutdownContext(context.Background())
	<-r.done
	if err != nil {
		return err
	}
	return r.err
}
