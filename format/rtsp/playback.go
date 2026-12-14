package rtsp

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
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

type pendingRequest struct {
	seq     uint
	reply   chan Response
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
	p.pending = append(p.pending, &pendingRequest{seq: seq, reply: make(chan Response, 1)})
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
	seq, err := strconv.ParseUint(res.Headers.Get("CSeq"), 10, strconv.IntSize)
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.pending {
		if r.seq == uint(seq) {
			select {
			case r.reply <- res:
			default:
			}
			return
		}
	}
}

// ReadResponse claims the oldest unclaimed command. A repeated PLAY
// waits for its own sequence even if earlier commands are outstanding.
func (p *playback) response(seq uint, timeout time.Duration) (Response, error) {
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
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case res := <-target.reply:
		return res, nil
	case <-p.full:
		// A reply already buffered before the queue filled takes precedence.
		select {
		case res := <-target.reply:
			return res, nil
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
			return res, nil
		default:
			return Response{}, p.err
		}
	case <-expired:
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
