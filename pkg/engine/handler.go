package engine

import (
	"log"
	"net"
	"sync"
	"time"

	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

var responses = sync.Pool{New: func() any { return new(responseBuffer) }}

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

	remote := w.RemoteAddr()
	if remote != nil {
		var host string
		switch a := remote.(type) {
		case *net.UDPAddr:
			host = clientIP(a.IP, a.Zone)
		case *net.TCPAddr:
			host = clientIP(a.IP, a.Zone)
		default:
			host, _, _ = net.SplitHostPort(a.String())
		}
		if host != "" {
			e.stats.TrackClient(host)
			if observation != nil {
				observation.Client = host
			}
		}
	}

	for _, q := range r.Question {
		e.stats.TrackDomain(entry.Normalize(q.Name))
	}

	message := responses.Get().(*responseBuffer)
	defer func() { *message = responseBuffer{}; responses.Put(message) }()
	message.MsgHdr = dns.MsgHdr{Id: r.Id, Response: true, Opcode: r.Opcode, RecursionDesired: r.RecursionDesired, CheckingDisabled: r.CheckingDisabled}
	if len(r.Question) > 0 {
		message.Question = r.Question[:1]
	}
	message.RecursionAvailable = true
	switch {
	case r.Opcode != dns.OpcodeQuery:
		message.Rcode = dns.RcodeNotImplemented
	case len(r.Question) != 1:
		message.Rcode = dns.RcodeFormatError
	default:
		e.query(r, message, observation)
	}
	if e.options.QueryLog && len(r.Question) > 0 {
		log.Printf("DNS %s %s %s", r.Question[0].Name, dns.Type(r.Question[0].Qtype), dns.RcodeToString[message.Rcode])
	}
	if _, udp := remote.(*net.UDPAddr); udp {
		size := dns.MinMsgSize
		if opt := r.IsEdns0(); opt != nil {
			size = max(size, int(opt.UDPSize()))
		}
		message.Truncate(size)
	} else if len(message.Answer)+len(message.Ns)+len(message.Extra) > 1 {
		message.Compress = true
	}

	err := w.WriteMsg(&message.Msg)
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

func clientIP(ip net.IP, zone string) string {
	if len(ip) == 0 {
		return ""
	}
	if zone != "" {
		return ip.String() + "%" + zone
	}
	return ip.String()
}
