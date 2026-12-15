// Package ts is the media-agnostic MPEG-2 transport stream layer shared by
// the fixers.
//
// A Transformer reads a transport stream, passes every packet through in its
// original order, and lets a Handler decide what happens to the PES packets
// of the elementary streams it selected:
//
//	input -> PacketReader (sync) -> PSI tracking (PAT, PMT) -> per-PID
//	continuity check -> PES reassembly into Units -> Handler -> Emitter
//	(keep, replace, insert) -> output
//
// A fixer is essentially a Handler: it receives each PES packet as a Unit
// with its time stamps and the exact positions where transport packets were
// lost (Unit.Gaps), and answers with Emitter.Keep, Emitter.Replace,
// Emitter.InsertBefore or Emitter.Append. Units that are not damaged must be
// kept, which makes an undamaged stream pass through byte-identical.
//
//	output = ts.NewTransformer(input, ts.Config{
//		Select: func(program ts.Program, stream ts.Stream) (handler ts.Handler) {
//			if stream.Type != ts.StreamTypeAACADTS {
//				return
//			}
//			handler = newHandler(stream) // one state machine per PID
//			return
//		},
//	})
//
// # Loss detection
//
// Loss is detected from the continuity_counter with the rules of ISO/IEC
// 13818-1 (packets without payload do not count, one duplicate is legal,
// discontinuity_indicator excuses a jump), from scrambled packets, from
// packets with transport_error_indicator or an impossible header, and from
// lost packet synchronization. The package never infers loss from time
// stamps: a fixer should count missing access units from PTS/DTS only where
// a Gap, a Suspect or its own elementary stream checks give evidence, and
// should not trust time stamp differences across Unit.Discontinuity or
// Unit.PCRDiscontinuity. Always use Timestamp.Sub and Timestamp.Add, never
// raw arithmetic, because time stamps wrap at 2^33.
//
// A loss of exactly 16 packets on one PID is invisible to its counter. Such
// a loss normally shows on other PIDs too, which a unit reports as Suspects.
//
// # Output rules
//
// Packets are never dropped, only rewritten, so other PIDs keep their
// position relative to the PCR. When a replacement is smaller than the
// original, the packets left over become null packets (or adaptation-only
// packets if they carry a PCR or other adaptation field data). When it is
// larger, or when Emitter.InsertBefore or Emitter.Append is used, new packets
// are inserted and the stream grows. PCR values are never rewritten.
//
// Packets with transport_error_indicator or an invalid header are never
// interpreted. They pass through unchanged, unless they claim a selected PID
// and the unit they fall into is replaced, in which case their slot is reused.
//
// Input bytes that belong to no packet are not passed on, so the output is
// always a sequence of whole packets: bytes in front of the first packet,
// bytes skipped to regain packet synchronization and a partial packet at the
// end of the input. A packet whose sync byte is damaged is among them,
// whatever its PID was. Where bytes were skipped between packets, the units
// of the selected streams that are being assembled carry a Gap or a Suspect
// with CauseSync.
//
// # Memory
//
// Everything streams. Packets wait in a queue only while a unit of a
// selected PID in front of them is not emitted; Config bounds that queue and
// the size of a unit. When a bound is hit the handler is flushed with
// FlushPressure and whatever it still holds is kept unchanged, so pressure
// never fails the stream.
//
// A PES packet that exceeds a bound is delivered in pieces: a unit closed
// with CloseSplit followed by units with Continuation set. The pieces are
// not damaged by that. A handler either keeps them or replaces them one by
// one, writing every continuation with PES.Continuation so that no PES
// header is invented in the middle of an access unit.
//
// # Limits of the detection
//
// When a whole multiple of 188 bytes is cut out of the input in the middle
// of a packet, the packet alignment survives and the two halves around the
// cut read as one valid packet. Its bytes then sit in front of the Gap that
// the continuity counter reports right behind it, so the last 184 bytes in
// front of a Gap deserve less trust than the rest.
package ts
