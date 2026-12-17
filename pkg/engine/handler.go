package engine

import (
	"net"
	"time"

	"github.com/miekg/dns"
)

func (e *Engine) handler(w dns.ResponseWriter, r *dns.Msg) {
	var observation *QueryObservation
	var started time.Time
	if e.observeQuery != nil {
		started = time.Now()
		observation = &QueryObservation{}
		if len(r.Question) > 0 {
			observation.Domain = r.Question[0].Name
			observation.Type = dns.Type(r.Question[0].Qtype).String()
		}
	}

	e.stats.TotalQueries.Add(1)
	e.stats.RecordQuery()

	if addr := w.RemoteAddr(); addr != nil {
		host, _, err := net.SplitHostPort(addr.String())
		if err == nil {
			e.stats.TrackClient(host)
			if observation != nil {
				observation.Client = host
			}
		}
	}

	for _, q := range r.Question {
		e.stats.TrackDomain(q.Name)
	}

	message := dns.Msg{}
	message.SetReply(r)
	if r.Opcode == dns.OpcodeQuery {
		e.query(&message, observation)
	} else {
		e.forward(&message, observation)
	}

	err := w.WriteMsg(&message)
	if observation == nil {
		return
	}
	observation.Time = time.Now()
	observation.Duration = observation.Time.Sub(started)
	observation.ReplyCode = dns.RcodeToString[message.Rcode]
	if err != nil {
		observation.Outcome = "WRITE_ERROR"
	} else if observation.Outcome == "" {
		observation.Outcome = observation.ReplyCode
	}
	if observation.Source == "" {
		observation.Source = SourceOther
	}
	e.observeQuery(*observation)
}
