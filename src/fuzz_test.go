package main

import "testing"

// Never a crash on any subtitle file or name.
func FuzzSubtitles(f *testing.F) {
	f.Add([]byte("1\n00:00:01,000 --> 00:00:02,000\nΓεια σου κόσμε\n"), "Movie.el.forced.srt", "Movie")
	f.Add([]byte{0xff, 0xfe, 'h', 0, 'i', 0}, "x.srt", "x")
	f.Fuzz(func(t *testing.T, b []byte, name, base string) {
		if text, _, ok := decodeText(b); ok {
			detectLanguage(text)
			stripTags(text)
		}
		parseSubName(name, base)
		namedAfter(name, base)
		langFromToken(name, true)
	})
}
