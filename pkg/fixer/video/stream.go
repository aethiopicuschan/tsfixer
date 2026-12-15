package video

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// outcome is the decision of a strategy for one unit.
type outcome struct {
	// ahead is added as new packets right in front of the unit, whether it
	// is kept or replaced. It is meant for pictures that were lost entirely
	// between the unit before and this one.
	ahead []ts.PES
	// keep passes the unit through unchanged. pes is ignored then.
	keep bool
	// pes replaces the unit. An empty list removes it.
	pes []ts.PES
	// behind is added as new packets right behind the unit, whether it is
	// kept or replaced.
	behind []ts.PES
	// markLoss reports that pictures are missing in front of the unit and
	// are not filled in. If packets are rewritten there, which hides the
	// jump of the continuity_counter, the loss is marked anew.
	markLoss bool
}

// strategy decides what becomes of the units of a video stream. One
// strategy serves one elementary stream and may keep state between units.
type strategy interface {
	// conceal returns the outcome for the unit of a. It is called once for
	// every unit in decode order, except for the units that must not be
	// touched (assessment.untouchable), which are kept without asking.
	conceal(a *assessment) (out outcome)
}

// resetter is implemented by a strategy that follows the stream from unit
// to unit and has to know when a unit was kept without asking it.
type resetter interface {
	// reset tells the strategy that the units it has seen so far say
	// nothing about the units that follow.
	reset()
}

// handler is the ts.Handler shared by the video fixers. It holds back one
// unit, because a unit can only be assessed when the decode time of the unit
// behind it is known, assesses it and lets its strategy decide.
type handler struct {
	strategy strategy
	assessor assessor
	state    decodeState
	// pending is the unit that waits for its successor.
	pending *ts.Unit
	// rewritten reports that the unit before the pending one was not
	// passed on as it was, so the packets that follow are renumbered.
	rewritten bool
	// evidence reports that the unit before the pending one was damaged,
	// rewritten or accompanied by a loss on another stream.
	evidence bool
}

// Ensure handler implements ts.Handler.
var _ ts.Handler = (*handler)(nil)

// Unit settles the unit received before u and holds u back.
func (h *handler) Unit(u *ts.Unit, e *ts.Emitter) (err error) {
	err = h.settle(u, e)
	h.pending = u
	return
}

// Flush settles the unit that is held back.
func (h *handler) Flush(e *ts.Emitter, reason ts.FlushReason) (err error) {
	err = h.settle(nil, e)
	return
}

// settle assesses the pending unit, with next as its successor if there is
// one, and emits what the strategy decides.
func (h *handler) settle(next *ts.Unit, e *ts.Emitter) (err error) {
	u := h.pending
	h.pending = nil
	if u == nil || u.Emitted() {
		return
	}
	a := h.assessor.assess(u, h.state, next)
	h.state = a.after
	out := outcome{keep: true}
	if !a.untouchable {
		out = h.strategy.conceal(a)
	} else if r, ok := h.strategy.(resetter); ok {
		r.reset()
	}
	evidence := a.damaged || !out.keep || len(u.Suspects) > 0 || len(u.Gaps) > 0 || u.LostBefore > 0
	if out.keep && !a.untouchable && !a.damaged && !u.HeaderLost &&
		(len(u.Gaps) > 0 || ((evidence || h.evidence) && repeated(u))) {
		// The unit is complete, but its packets are not what they should
		// be, and it is written anew. Either packets were lost that held
		// nothing of it (stuffing, or what lay behind its last slice): the
		// packets are continuous again then. Or a transport packet arrived
		// twice, which is legal and which the transport layer passes on,
		// but decoders exist that read its payload twice (FFmpeg): next to
		// a loss, where recorders repeat packets, the copy is left out.
		out.keep = false
		out.pes = []ts.PES{{RawHeader: u.RawHeader, Payload: u.Payload, RandomAccess: u.RandomAccess}}
	}
	h.evidence = evidence
	rewrites := !out.keep || len(out.ahead) > 0
	if out.markLoss && (h.rewritten || rewrites) {
		e.MarkLoss()
	}
	h.rewritten = rewrites || len(out.behind) > 0
	if len(out.ahead) > 0 {
		err = e.InsertBefore(u, out.ahead...)
	}
	switch {
	case err != nil:
	case out.keep:
		err = e.Keep(u)
	default:
		err = e.Replace(u, out.pes...)
	}
	if err == nil && len(out.behind) > 0 {
		err = e.Append(out.behind...)
	}
	return
}

// repeated reports whether an undamaged unit occupies more transport
// packets than its PES packet needs, which is how a packet that was sent or
// recorded twice shows. Stuffing in adaptation fields can have the same
// effect, so this alone is no reason to touch a unit.
func repeated(u *ts.Unit) (ok bool) {
	ok = u.Packets() > ts.PacketCount(ts.PES{RawHeader: u.RawHeader, Payload: u.Payload, RandomAccess: u.RandomAccess})
	return
}

// transform returns the transport stream of input with every MPEG-2 video
// stream passed through a handler of its own, whose strategy is made by
// create. All other streams pass through unchanged.
func transform(input io.Reader, create func() (s strategy)) (output io.Reader) {
	output = ts.NewTransformer(input, ts.Config{
		Select: func(program ts.Program, stream ts.Stream) (handler ts.Handler) {
			handler = selectVideo(stream, create)
			return
		},
	})
	return
}

// selectVideo returns a new handler with a strategy made by create if
// stream is an MPEG-2 video stream, and nil otherwise.
func selectVideo(stream ts.Stream, create func() (s strategy)) (handler ts.Handler) {
	if stream.Type != ts.StreamTypeMPEG2Video {
		return
	}
	handler = newHandler(create())
	return
}

// newHandler creates the handler of one video stream.
func newHandler(s strategy) (h *handler) {
	h = &handler{strategy: s}
	return
}

// replacement returns the outcome that replaces the unit of a by a single
// PES packet with the given payload under the original PES header. A unit
// whose PES header is lost, or of which nothing is left, is removed.
func replacement(a *assessment, payload []byte) (out outcome) {
	u := a.unit
	if u.HeaderLost || len(payload) == 0 {
		return
	}
	out.pes = []ts.PES{{RawHeader: u.RawHeader, Payload: payload, RandomAccess: u.RandomAccess}}
	return
}
