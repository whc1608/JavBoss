package cover

import "testing"

func TestNormalizeCoverURL(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{
			"https://tp.spfcas.com/abc/small_covers/ABP-123/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ABP-123/ABP-123.jpg",
		},
		{
			"https://tp.spfcas.com/rhe951l4q/covers/ABP/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ABP/ABP-123.jpg",
		},
		{
			"https://c0.jdbstatic.com/thumbs/ab/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ab/ABP-123.jpg",
		},
		{
			"https://tp.spfcas.com/abc/small_covers/ABP%20123/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ABP%20123/ABP-123.jpg",
		},
		{
			"https://pics.dmm.co.jp/mono/movie/adult/abp123/abp123ps.jpg",
			"https://pics.dmm.co.jp/mono/movie/adult/abp123/abp123pl.jpg",
		},
	} {
		if got := NormalizeCoverURL(tc.in); got != tc.want {
			t.Errorf("NormalizeCoverURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeCoverURLLeavesOthersAlone(t *testing.T) {
	for _, in := range []string{
		"",
		"https://www.javbus.com/pics/cover/brt2_b.jpg",
		"https://example.com/covers/ABP-123.jpg",
		"not a url",
	} {
		if got := NormalizeCoverURL(in); got != in {
			t.Errorf("NormalizeCoverURL(%q) = %q, want unchanged", in, got)
		}
	}
}
