package video_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// respec returns three groups of pictures with change applied to every picture.
func respec(change func(spec *frameSpec)) (specs []frameSpec) {
	specs = gops(3)
	for i := range specs {
		change(&specs[i])
	}
	return
}

// unalignedStream returns a stream in which every picture is spread over two
// PES packets, the second of which begins with a slice.
func unalignedStream() (data []byte) {
	b := tstest.NewBuilder()
	b.AddProgram(ts.Program{
		Number:  1,
		PMTPID:  testPMTPID,
		PCRPID:  testPCRPID,
		Streams: []ts.Stream{{PID: testVideoPID, Type: ts.StreamTypeMPEG2Video}},
	})
	b.PSI()
	for i, spec := range gops(2) {
		header := videoHeader(i, spec.codingType)
		es := codedPicture(spec, i, 1, 19)
		half := sliceOffset(es, 9)
		b.PES(testVideoPID, ts.PES{Header: header, Payload: es[:half]})
		b.PES(testVideoPID, ts.PES{Header: ts.PESHeader{StreamID: 0xE0, PTS: ts.NoTimestamp, DTS: ts.NoTimestamp, Unbounded: true}, Payload: es[half:]})
	}
	data = b.Bytes()
	return
}

func TestFix_Untouched(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name  string
		input func() (data []byte)
	}{
		{
			name: "empty",
			input: func() (data []byte) {
				data = []byte{}
				return
			},
		},
		{
			name: "undamaged stream",
			input: func() (data []byte) {
				data = buildStream(gops(3), 2).data
				return
			},
		},
		{
			name: "undamaged stream that starts in the middle of a group of pictures",
			input: func() (data []byte) {
				data = buildStream(gops(3)[3:], 1).data
				return
			},
		},
		{
			name: "undamaged stream without a sequence header",
			input: func() (data []byte) {
				data = buildStream(respec(func(spec *frameSpec) {
					spec.noHeaders = true
				}), 1).data
				return
			},
		},
		{
			name: "hole in the time stamps without any sign of a loss",
			input: func() (data []byte) {
				specs := gops(3)
				for i := 9; i < len(specs); i++ {
					specs[i].shift = 1
				}
				data = buildStream(specs, 2).data
				return
			},
		},
		{
			name: "time stamps that step back without any sign of a loss",
			input: func() (data []byte) {
				specs := gops(3)
				specs[10].shift, specs[11].shift = 1, -1
				data = buildStream(specs, 2).data
				return
			},
		},
		{
			name: "two pictures in every PES packet",
			input: func() (data []byte) {
				data = buildStream(respec(func(spec *frameSpec) {
					spec.suffix = codedPicture(frameSpec{codingType: video.PictureTypeB, temporalReference: 1}, 1, 1, 0)
				}), 2).data
				return
			},
		},
		{
			name: "loss on another PID only",
			input: func() (data []byte) {
				s := buildStream(gops(3), 2)
				data = tstest.Drop(s.data, s.audio[4], s.audio[9]+1)
				return
			},
		},
		{
			name: "recording that ends in the middle of a picture",
			input: func() (data []byte) {
				s := buildStream(gops(3), 2)
				data = s.data[:(s.first[17]+1+8*s.packetsPerSlice)*ts.PacketSize]
				return
			},
		},
		{
			name: "video that is scrambled as a whole",
			input: func() (data []byte) {
				data = buildStream(gops(3), 2).data
				data = tstest.Scramble(data, tstest.PacketsOf(data, testVideoPID)...)
				return
			},
		},
		{
			name: "scrambled stretch in the middle of the video",
			input: func() (data []byte) {
				s := buildStream(gops(3), 2)
				packets := tstest.PacketsOf(s.data, testVideoPID)
				from := slices.Index(packets, s.first[7]+5)
				to := slices.Index(packets, s.first[10]+9)
				data = tstest.Scramble(s.data, packets[from:to]...)
				return
			},
		},
		{
			name: "scrambled packets next to a loss on another PID",
			input: func() (data []byte) {
				s := buildStream(gops(3), 2)
				data = tstest.Scramble(s.data, s.rowPackets(9, 4, 6)...)
				data = tstest.Drop(data, s.audio[8])
				return
			},
		},
		{
			name: "damaged field pictures",
			input: func() (data []byte) {
				s := buildStream(respec(func(spec *frameSpec) {
					spec.structure = video.StructureTop
					spec.rows = testMBHeight / 2
				}), 2)
				data = s.dropRows(9, 3, 5)
				return
			},
		},
		{
			name: "damaged MPEG-1 video",
			input: func() (data []byte) {
				s := buildStream(respec(func(spec *frameSpec) {
					spec.legacy = true
				}), 2)
				data = s.dropRows(9, 3, 5)
				return
			},
		},
		{
			name: "damaged stream whose pictures are not aligned with PES packets",
			input: func() (data []byte) {
				data = unalignedStream()
				data = tstest.DropOf(data, testVideoPID, 40, 43)
				return
			},
		},
	}

	fixers := []types.Fixer{video.NewTrim(), video.NewSlice(), video.NewMV(), video.NewAuto(), video.NewFreeze()}

	for _, tc := range testcases {
		for _, fixer := range fixers {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				input := tc.input()
				out := fix(t, fixer, input)
				assert.True(t, len(input) == len(out) && string(input) == string(out), "output differs from input")
			})
		}
	}
}

func TestFix_Garbage(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name  string
		input []byte
	}{
		{
			name:  "single byte",
			input: []byte{0x47},
		},
		{
			name:  "text",
			input: []byte("tsfixer"),
		},
	}

	fixers := []types.Fixer{video.NewTrim(), video.NewSlice(), video.NewMV(), video.NewAuto(), video.NewFreeze()}

	for _, tc := range testcases {
		for _, fixer := range fixers {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				// Without packet synchronization nothing can be passed on.
				output, err := fixer.Fix(bytesReader(tc.input))
				assert.NoError(t, err)
				if !assert.NotNil(t, output) {
					return
				}
				buffer := make([]byte, 16)
				n, err := output.Read(buffer)
				assert.Zero(t, n)
				assert.Error(t, err)
			})
		}
	}
}
