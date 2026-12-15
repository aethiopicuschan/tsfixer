package ts_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

func TestClassify(t *testing.T) {
	t.Parallel()

	type step struct {
		packet     ts.Packet
		different  bool
		wantResult ts.CCResult
		wantLost   int
	}
	payload := func(cc uint8) ts.Packet {
		return ts.Packet{PID: 0x100, HasPayload: true, CC: cc, Valid: true}
	}
	adaptation := func(cc uint8) ts.Packet {
		return ts.Packet{PID: 0x100, HasAdaptation: true, CC: cc, Valid: true}
	}
	discontinuity := func(p ts.Packet) ts.Packet {
		p.HasAdaptation, p.Discontinuity = true, true
		return p
	}

	testcases := []struct {
		name string
		// verified tells that the packets were really compared.
		verified bool
		steps    []step
	}{
		{
			name: "consecutive counters with wrap",
			steps: []step{
				{packet: payload(14)}, {packet: payload(15)}, {packet: payload(0)}, {packet: payload(1)},
			},
		},
		{
			name: "first packet is never a loss",
			steps: []step{
				{packet: payload(9)},
			},
		},
		{
			name: "null packets are ignored",
			steps: []step{
				{packet: ts.Packet{PID: ts.PIDNull, HasPayload: true, CC: 3}},
				{packet: ts.Packet{PID: ts.PIDNull, HasPayload: true, CC: 9}},
			},
		},
		{
			name: "adaptation only packets repeat the counter",
			steps: []step{
				{packet: payload(4)}, {packet: adaptation(4)}, {packet: adaptation(4)}, {packet: payload(5)},
			},
		},
		{
			name: "PCR only PID with a constant counter",
			steps: []step{
				{packet: adaptation(0)}, {packet: adaptation(0)}, {packet: adaptation(0)},
			},
		},
		{
			name: "adaptation only packet reveals a loss",
			steps: []step{
				{packet: payload(4)},
				{packet: adaptation(7), wantResult: ts.CCLoss, wantLost: 3},
				{packet: payload(8)},
			},
		},
		{
			name: "jump",
			steps: []step{
				{packet: payload(4)},
				{packet: payload(6), wantResult: ts.CCLoss, wantLost: 1},
				{packet: payload(7)},
			},
		},
		{
			name: "jump backwards counts modulo 16",
			steps: []step{
				{packet: payload(4)},
				{packet: payload(3), wantResult: ts.CCLoss, wantLost: 14},
			},
		},
		{
			name: "one duplicate is legal",
			steps: []step{
				{packet: payload(4)},
				{packet: payload(4), wantResult: ts.CCDuplicate},
				{packet: payload(5)},
			},
		},
		{
			name: "second duplicate is a loss",
			steps: []step{
				{packet: payload(4)},
				{packet: payload(4), wantResult: ts.CCDuplicate},
				{packet: payload(4), wantResult: ts.CCLoss, wantLost: 15},
				{packet: payload(5)},
			},
		},
		{
			name: "same counter with different content is a loss",
			steps: []step{
				{packet: payload(4)},
				{packet: payload(4), different: true, wantResult: ts.CCLoss, wantLost: 15},
				{packet: payload(4), wantResult: ts.CCDuplicate},
			},
		},
		{
			name: "discontinuity_indicator excuses a jump",
			steps: []step{
				{packet: payload(4)},
				{packet: discontinuity(payload(11))},
				{packet: payload(12)},
				{packet: payload(14), wantResult: ts.CCLoss, wantLost: 1},
			},
		},
		{
			name: "duplicate of a packet with discontinuity_indicator",
			steps: []step{
				{packet: payload(4)},
				{packet: discontinuity(payload(11))},
				{packet: discontinuity(payload(11)), wantResult: ts.CCDuplicate},
				{packet: payload(12)},
			},
		},
		{
			name: "discontinuity_indicator with the same counter and other content",
			steps: []step{
				{packet: payload(4)},
				{packet: discontinuity(payload(4)), different: true},
				{packet: payload(5)},
			},
		},
		{
			name:     "every further copy is a duplicate when the bytes were compared",
			verified: true,
			steps: []step{
				{packet: payload(4)},
				{packet: payload(4), wantResult: ts.CCDuplicate},
				{packet: payload(4), wantResult: ts.CCDuplicate},
				{packet: payload(4), wantResult: ts.CCDuplicate},
				{packet: payload(5)},
			},
		},
		{
			name:     "compared and different content with the same counter is a loss",
			verified: true,
			steps: []step{
				{packet: payload(4)},
				{packet: payload(4), wantResult: ts.CCDuplicate},
				{packet: payload(4), different: true, wantResult: ts.CCLoss, wantLost: 15},
			},
		},
		{
			name: "discontinuity_indicator on an adaptation only packet",
			steps: []step{
				{packet: payload(4)},
				{packet: discontinuity(adaptation(9))},
				{packet: payload(10)},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var classifier ts.Classifier
			for i, s := range tc.steps {
				result, lost := classifier.Classify(s.packet, !s.different, tc.verified)
				assert.Equal(t, s.wantResult, result, "step %d", i)
				assert.Equal(t, s.wantLost, lost, "step %d", i)
			}
		})
	}
}
