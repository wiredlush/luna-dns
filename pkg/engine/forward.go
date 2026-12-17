package engine

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"time"

	"github.com/miekg/dns"
	"github.com/wiredlush/luna-dns/pkg/config"
)

func (e *Engine) forward(message *dns.Msg, observation *QueryObservation) {
	for _, q := range message.Question {
		e.blocklistMu.RLock()
		ip, err := e.blocklistTree.Search(q.Name[:len(q.Name)-1])
		e.blocklistMu.RUnlock()
		if ip == "" || err != nil {
			continue
		}
		e.stats.BlockedQueries.Add(1)
		e.stats.RecordBlocked()
		log.Printf("Blocked: %s: %s\n", q.Name[:len(q.Name)-1], ip)

		rr, err := dns.NewRR(fmt.Sprintf("%s A %s", q.Name, ip))
		if err == nil {
			message.Answer = append(message.Answer, rr)
			if observation != nil {
				observation.Source = SourceBlocked
				observation.Domain = q.Name
				observation.Type = dns.Type(q.Qtype).String()
			}
			return
		}
	}

	cachedAnswer := e.cache.Search(message.Question)
	if cachedAnswer != nil {
		e.stats.CacheHits.Add(1)
		log.Printf("Entry found in cache: %v\n", cachedAnswer)
		message.Answer = cachedAnswer
		if observation != nil {
			observation.Source = SourceCache
		}
		return
	}
	e.stats.CacheMisses.Add(1)
	if observation != nil {
		observation.CacheMiss = true
	}

	e.dnsMu.RLock()
	forwardChain := e.buildForwardChain()
	e.dnsMu.RUnlock()

	if len(forwardChain) == 0 {
		if observation != nil {
			observation.Outcome = "NO_FORWARDER"
		}
		return
	}

	if observation != nil {
		observation.Source = SourceForwarded
	}

	for _, server := range forwardChain {
		outcome, duration, err := e.forwardRequest(server, message)
		if observation != nil {
			observation.Outcome = outcome
			observation.Attempts = append(observation.Attempts, ForwarderAttempt{
				Address: server.Addr, Network: server.Network, Outcome: outcome, Duration: duration,
			})
		}
		if err == nil {
			break
		}

		log.Printf("%s (%s): %s\n", server.Addr, server.Network, err)
	}

	e.dnsMu.Lock()
	if len(e.dns) > 0 {
		e.forwardIndex = (e.forwardIndex + 1) % len(e.dns)
	}
	e.dnsMu.Unlock()
}

func (e *Engine) buildForwardChain() []config.DNS {
	if e.forwardIndex >= len(e.dns) {
		return slices.Clone(e.dns)
	}

	return append(slices.Clone(e.dns[e.forwardIndex:]), e.dns[:e.forwardIndex]...)
}

func (e *Engine) forwardRequest(server config.DNS, message *dns.Msg) (string, time.Duration, error) {
	client := &dns.Client{Net: server.Network}
	request := formatMessage(message)

	started := time.Now()
	response, _, err := client.Exchange(request, server.Addr)
	duration := time.Since(started)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "TIMEOUT", duration, err
		}
		return "NETWORK_ERROR", duration, err
	}
	if response == nil {
		return "INVALID_RESPONSE", duration, fmt.Errorf("empty DNS response")
	}
	if response.Rcode != dns.RcodeSuccess {
		outcome := dns.RcodeToString[response.Rcode]
		if outcome == "" {
			outcome = fmt.Sprintf("RCODE_%d", response.Rcode)
		}
		return outcome, duration, fmt.Errorf("upstream returned %s", outcome)
	}

	if len(response.Answer) > 0 {
		message.Answer = response.Answer
		log.Printf("%s (%s) -> %s\n", server.Addr, server.Network, response.Answer)
		go e.cache.Insert(message.Question, response.Answer)
	}

	return "NOERROR", duration, nil
}

func formatMessage(original *dns.Msg) *dns.Msg {
	id := func() uint16 {
		var output uint16
		binary.Read(rand.Reader, binary.BigEndian, &output)
		return output
	}

	message := &dns.Msg{}
	original.CopyTo(message)

	message.MsgHdr = dns.MsgHdr{}
	message.Id = id()
	message.RecursionDesired = true

	return message
}
