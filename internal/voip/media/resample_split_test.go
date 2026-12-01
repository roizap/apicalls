package media

import "testing"

func TestSplitOpusFrames(t *testing.T) {
	cases := []struct{ in, frames int }{
		{0, 0}, {960, 1}, {2880, 3}, {2880 + 111, 4}, {5760, 6},
	}
	for _, c := range cases {
		pcm := make([]float32, c.in)
		for i := range pcm {
			pcm[i] = 0.5
		}
		got := SplitOpusFrames(pcm)
		if len(got) != c.frames {
			t.Fatalf("in=%d: %d quadros, quer %d", c.in, len(got), c.frames)
		}
		total := 0
		for _, f := range got {
			if len(f) != OpusFrame48k {
				t.Fatalf("in=%d: quadro com %d amostras", c.in, len(f))
			}
			for _, s := range f {
				if s == 0.5 {
					total++
				}
			}
		}
		if total != c.in {
			t.Fatalf("in=%d: %d amostras preservadas", c.in, total)
		}
	}
}
