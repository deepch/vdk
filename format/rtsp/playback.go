package rtsp

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"time"
)

// A full queue applies TCP backpressure. Each interleaved length is 16 bits,
// so the queue holds at most about 4 MiB even if the application stops reading.
const maxPlaybackBlocks = 64
const maxPendingRequests = 32

// ErrMediaQueueFull indicates that ReadResponse cannot reach the reply
// until ReadPacket drains media. Retry ReadResponse after making space.
var ErrMediaQueueFull = errors.New("rtsp: media queue full; read packets before retrying ReadResponse")

type routedReply struct {
	response Response
	queued   int // TCP blocks preceding the reply on the wire
}

type pendingRequest struct {
	seq     uint
	reply   chan routedReply
	waiting bool
}

type playback struct {
	blocks  chan []byte
	full    chan struct{}
	cancel  chan struct{}
	done    chan struct{}
	err     error // published by closing done and blocks
	mu      sync.Mutex
	pending []*pendingRequest
}

// Register before writing. Only foreground requests reserve a slot, so
// absent, duplicate or late OPTIONS replies cannot grow the pending list.
func (p *playback) register(seq uint) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) >= maxPendingRequests {
		return fmt.Errorf("rtsp: too many outstanding requests")
	}
	p.pending = append(p.pending, &pendingRequest{seq: seq, reply: make(chan routedReply, 1)})
	return nil
}

func (p *playback) forget(seq uint) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, r := range p.pending {
		if r.seq == seq {
			p.pending = slices.Delete(p.pending, i, i+1)
			return
		}
	}
}

func (p *playback) route(res Response) {
	if res.StatusCode < 200 {
		return
	}
	seq, err := res.cseq()
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.pending {
		if r.seq == seq {
			select {
			case r.reply <- routedReply{res, len(p.blocks)}:
			default:
			}
			return
		}
	}
}

// ReadResponse claims the oldest unclaimed command. A repeated PLAY
// waits for its own sequence even if earlier commands are outstanding.
func (p *playback) response(seq uint, deadline time.Time) (Response, error) {
	return p.waitResponse(seq, deadline, false)
}

func (p *playback) waitResponse(seq uint, deadline time.Time, restart bool) (Response, error) {
	// In SyncAV mode PLAY is serialized with ReadPacket, so the exact
	// pre-reply prefix remains queued even if the reader has run ahead.
	accept := func(r routedReply) (Response, error) {
		if restart && r.response.StatusCode >= 200 && r.response.StatusCode < 300 {
			for range r.queued {
				<-p.blocks
			}
		}
		return r.response, nil
	}
	p.mu.Lock()
	var target *pendingRequest
	for _, r := range p.pending {
		if !r.waiting && (seq == 0 || seq == r.seq) {
			r.waiting = true
			target = r
			break
		}
	}
	p.mu.Unlock()
	if target == nil {
		return Response{}, fmt.Errorf("rtsp: no outstanding request")
	}
	retry := false
	defer func() {
		if !retry {
			p.forget(target.seq)
		}
	}()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return Response{}, os.ErrDeadlineExceeded
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case res := <-target.reply:
		return accept(res)
	case <-p.full:
		// A reply already buffered before the queue filled takes precedence.
		select {
		case res := <-target.reply:
			return accept(res)
		default:
		}
		if seq == 0 {
			p.mu.Lock()
			target.waiting = false
			p.mu.Unlock()
			retry = true
		}
		return Response{}, ErrMediaQueueFull
	case <-p.done:
		// A peer may close immediately after its final response.
		select {
		case res := <-target.reply:
			return accept(res)
		default:
			return Response{}, p.err
		}
	case <-timer.C:
		return Response{}, os.ErrDeadlineExceeded
	}
}

func (p *playback) block(timeout time.Duration) ([]byte, error) {
	// Draining a backlog should not allocate a timer per RTP packet.
	select {
	case b, ok := <-p.blocks:
		if !ok {
			return nil, p.err
		}
		return b, nil
	default:
	}
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case b, ok := <-p.blocks:
		if !ok {
			return nil, p.err
		}
		return b, nil
	case <-expired:
		return nil, os.ErrDeadlineExceeded
	}
}

// After PLAY this is the only user of the buffered reader. Timeouts apply
// to consumers, never to a partially read interleaved block.
func (p *playback) run(reader *Client) {
	defer close(p.done)
	defer close(p.blocks)
	for {
		res, err := reader.readWire()
		if err != nil {
			p.err = err
			if reader.udp != nil {
				reader.udp.fail(fmt.Errorf("rtsp: connection: %w", err))
			}
			return
		}
		if res.Block == nil {
			p.route(res)
			continue
		}
		if reader.udp != nil {
			continue
		}
		// Signal only while actually blocked. Keep ownership of this
		// block until a consumer frees space or Close cancels the reader.
		select {
		case p.blocks <- res.Block:
			continue
		default:
		}
		for {
			select {
			case p.blocks <- res.Block:
			case p.full <- struct{}{}:
				continue
			case <-p.cancel:
				p.err = net.ErrClosed
				return
			}
			break
		}
	}
}
