package ts_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// randomDamage applies a few random defects to data.
func randomDamage(r *rand.Rand, data []byte) []byte {
	// A cut breaks the packet alignment the other helpers need, so it comes last.
	cutAt, cutLen := -1, 0
	defects := 1 + r.IntN(6)
	for range defects {
		count := len(data) / ts.PacketSize
		index := 3 + r.IntN(count-3)
		switch r.IntN(8) {
		case 0:
			data = tstest.Drop(data, index)
		case 1:
			data = tstest.DropRange(data, index, min(index+1+r.IntN(40), count))
		case 2:
			data = tstest.SetTEI(data, index)
		case 3:
			data = tstest.Scramble(data, index)
		case 4:
			data = tstest.Duplicate(data, index)
		case 5:
			offset := r.IntN(ts.PacketSize)
			data = tstest.Corrupt(data, index, offset, 1+r.IntN(ts.PacketSize-offset))
		case 6:
			cutAt, cutLen = index*ts.PacketSize+r.IntN(ts.PacketSize), 1+r.IntN(400)
		case 7:
			// Exactly sixteen packets of one PID: invisible to its counter.
			if len(tstest.PacketsOf(data, videoPID)) >= 36 {
				data = tstest.DropOf(data, videoPID, 20, 36)
			}
		}
	}
	if cutAt >= 0 && cutAt+cutLen <= len(data) {
		data = tstest.CutBytes(data, cutAt, cutLen)
	}
	return data
}

// TestTransformer_Random throws random damage at random handlers and checks
// the invariants that must hold whatever happens.
func TestTransformer_Random(t *testing.T) {
	t.Parallel()

	const (
		modeKeep = iota
		modeReplaceDamaged
		modeReplaceAll
		modeMixed
		modeCount
	)

	for seed := range uint64(200) {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel()

			r := rand.New(rand.NewPCG(seed, 99))
			clean := buildStream(streamOptions{
				frames:        10 + r.IntN(10),
				videoSize:     500 + r.IntN(8000),
				pcrOnVideo:    r.IntN(2) == 0,
				secondProgram: r.IntN(3) == 0,
				versionChange: r.IntN(3) == 0,
				interleave:    r.IntN(2) == 0,
			})
			input := randomDamage(r, clean)
			mode := r.IntN(modeCount)
			limits := ts.Config{}
			if r.IntN(3) == 0 {
				limits.MaxPendingPackets = 1 + r.IntN(50)
			}
			if r.IntN(3) == 0 {
				limits.MaxUnitBytes = 100 + r.IntN(3000)
			}
			if r.IntN(3) == 0 {
				limits.MaxIdlePackets = 1 + r.IntN(50)
			}

			// The reference is what a keep-everything run makes of the input.
			reference := limits
			reference.Select = selectMedia()
			kept, err := transform(input, reference)
			if !assert.NoError(t, err) {
				return
			}
			if len(input)%ts.PacketSize == 0 && bytes.Equal(tstest.WithoutPID(input), tstest.WithoutPID(kept)) {
				assert.True(t, bytes.Equal(input, kept), "keeping changed an aligned stream")
			}

			selected := map[uint16]bool{}
			config := limits
			config.Select = func(program ts.Program, stream ts.Stream) ts.Handler {
				if stream.Type != ts.StreamTypeMPEG2Video && stream.Type != ts.StreamTypeAACADTS {
					return nil
				}
				selected[stream.PID] = true
				var held []*ts.Unit
				lookahead := r.IntN(4)
				emit := func(u *ts.Unit, e *ts.Emitter) error {
					if u.Emitted() {
						return nil
					}
					pes := ts.PES{Header: u.Header, Payload: u.Payload, RandomAccess: u.RandomAccess}
					if u.HeaderLost {
						pes.Header = ts.PESHeader{StreamID: 0xE0, PTS: 0, DTS: ts.NoTimestamp, Unbounded: true}
					}
					choice := mode
					if mode == modeMixed {
						choice = r.IntN(6)
					}
					switch {
					case choice == modeKeep, choice == modeReplaceDamaged && !u.Damaged():
						return e.Keep(u)
					case choice == modeReplaceDamaged, choice == modeReplaceAll:
						return e.Replace(u, pes)
					case choice == 3:
						return e.Replace(u)
					case choice == 4:
						if err := e.InsertBefore(u, pes); err != nil {
							return err
						}
						if r.IntN(2) == 0 {
							e.MarkLoss()
						}
						return e.Keep(u)
					default:
						pes.Payload = append(pattern(r.IntN(1000), r.IntN(5000)), pes.Payload...)
						pes.Header.Unbounded = true
						pes.Header.StreamID = 0xE0
						if len(pes.Payload) > 10 {
							pes.Breaks = []int{len(pes.Payload) / 2}
						}
						if err := e.Replace(u, pes, pes); err != nil {
							return err
						}
						return e.Append(pes)
					}
				}
				return handler{
					unit: func(u *ts.Unit, e *ts.Emitter) error {
						held = append(held, u)
						for len(held) > lookahead {
							if err := emit(held[0], e); err != nil {
								return err
							}
							held = held[1:]
						}
						return nil
					},
					flush: func(e *ts.Emitter, reason ts.FlushReason) error {
						for _, u := range held {
							if err := emit(u, e); err != nil {
								return err
							}
						}
						held = nil
						return nil
					},
				}
			}
			output, err := transform(input, config)
			if !assert.NoError(t, err) {
				return
			}

			// The output is packet aligned and other PIDs are untouched.
			assert.Zero(t, len(output)%ts.PacketSize)
			var pids []uint16
			for pid := range selected {
				pids = append(pids, pid)
			}
			assert.True(t, bytes.Equal(tstest.WithoutPID(kept, pids...), tstest.WithoutPID(output, pids...)), "other PIDs changed")
			if mode == modeKeep {
				assert.True(t, bytes.Equal(kept, output))
			}

			// No PCR of a selected PID that the transformer could trust is lost.
			for _, pid := range pids {
				assert.Equal(t, pcrValues(kept, pid), pcrValues(output, pid), "PCR on PID 0x%X", pid)

			}

			// When every unit is rewritten, the PID is continuous from its
			// first PES start on and holds only valid packets.
			if mode == modeReplaceAll || mode == modeReplaceDamaged {
				for _, pid := range pids {
					indices := tstest.PacketsOf(output, pid)
					// Packets in front of the first usable PES start pass through as they are.
					for len(indices) > 0 {
						if p := ts.ParsePacket(output[indices[0]*ts.PacketSize:]); p.PUSI && p.Valid && !p.TEI && p.HasPayload {
							break
						}
						indices = indices[1:]
					}
					if len(indices) == 0 {
						continue
					}
					var own []byte
					for _, index := range indices {
						own = append(own, output[index*ts.PacketSize:(index+1)*ts.PacketSize]...)
					}
					units, err := tstest.UnitsOf(output, pid)
					assert.NoError(t, err)
					if mode == modeReplaceAll && !limited(limits) {
						assert.Empty(t, tstest.ContinuityErrors(own), "PID 0x%X", pid)
						for i, u := range units {
							assert.Empty(t, u.Gaps, "PID 0x%X unit %d", pid, i)
						}
					}
				}
			}

			// A second run over the output never fails.
			_, err = transform(output, reference)
			assert.NoError(t, err)
		})
	}
}

// limited reports whether c sets a limit that makes units get kept
// automatically. A unit size limit alone only splits units.
func limited(c ts.Config) bool {
	return c.MaxPendingPackets != 0 || c.MaxIdlePackets != 0
}
