package engine

import "time"

type QuerySource string

const (
	SourceLocal     QuerySource = "local"
	SourceCache     QuerySource = "cache"
	SourceBlocked   QuerySource = "blocked"
	SourceForwarded QuerySource = "forwarded"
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

// SetQueryObserver installs an observer before the resolver starts.
func (e *Engine) SetQueryObserver(observer func(QueryObservation)) {
	e.observeQuery = observer
}

func (e *Engine) ListenAddress() (addr, network string) {
	return e.addr, e.network
}
