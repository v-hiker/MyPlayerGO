package mpv

import "testing"

func TestMpvCacheSecs(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{-1, mpvUnlimitedCacheSecs},
		{0, 60},
		{-5, 60},
		{15, 15},
		{30, 30},
		{60, 60},
		{120, 120},
		{300, 300},
	}
	for _, tc := range cases {
		if got := mpvCacheSecs(tc.in); got != tc.want {
			t.Errorf("mpvCacheSecs(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
