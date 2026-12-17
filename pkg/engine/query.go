package engine

import (
	"fmt"
	"log"

	"github.com/miekg/dns"
)

func (e *Engine) query(message *dns.Msg, observation *QueryObservation) {
	for _, q := range message.Question {
		switch q.Qtype {
		case dns.TypeA:
			e.hostMu.RLock()
			ip, err := e.hostTree.Search(q.Name[:len(q.Name)-1])
			e.hostMu.RUnlock()
			if ip == "" || err != nil {
				e.forward(message, observation)
				return
			}
			e.stats.CustomQueries.Add(1)
			e.stats.RecordCustom()
			log.Printf("%s: %s\n", q.Name[:len(q.Name)-1], ip)

			rr, err := dns.NewRR(fmt.Sprintf("%s A %s", q.Name, ip))
			if err == nil {
				message.Answer = append(message.Answer, rr)
				if observation != nil {
					observation.Source = SourceLocal
				}
			}
		default:
			e.forward(message, observation)
		}
	}
}
