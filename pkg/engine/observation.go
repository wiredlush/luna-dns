package engine

import "time"

type QuerySource string

const (
	SourceLocal     QuerySource = "local"
	SourceCache     QuerySource = "cache"
	SourceBlocked   QuerySource = "blocked"
	SourceForwarded QuerySource = "forwarded"
	SourceCoalesced QuerySource = "coalesced"
	SourceOther     QuerySource = "other"
)

type ForwarderAttempt struct {
	Address  string
	Network  string
	Outcome  string
	Duration time.Duration
}

type QueryObservation struct {
	Time      time.Time
	Client    string
	Domain    string
	Type      string
	Source    QuerySource
	Outcome   string
	ReplyCode string
	CacheMiss bool
	Duration  time.Duration
	Attempts  []ForwarderAttempt
}

func (e *Engine) SetQueryObserver(observer func(QueryObservation)) {
	e.observeQuery = observer
}

func (e *Engine) ListenAddress() (addr, network string) {
	e.life.Lock()
	defer e.life.Unlock()
	if e.run != nil && !e.run.started.IsZero() && !e.run.stopping {
		if ln := e.run.server.Listener; ln != nil {
			return ln.Addr().String(), e.network
		}
		if conn := e.run.server.PacketConn; conn != nil {
			return conn.LocalAddr().String(), e.network
		}
	}
	return e.addr, e.network
}
