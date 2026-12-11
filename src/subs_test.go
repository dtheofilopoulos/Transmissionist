package main

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var dialogue = map[string]string{
	"en": "I don't know what you want from me. This is not your house and you have to go now. We were just talking about it, and he said that it was fine. What are you doing here? Just tell me the truth for once. I know you are scared, but we have to go with them.",
	"el": "Δεν ξέρω τι θέλεις από μένα. Αυτό δεν είναι το σπίτι σου και πρέπει να φύγεις τώρα. Μιλούσαμε γι' αυτό και είπε ότι είναι εντάξει. Τι κάνεις εδώ; Πες μου την αλήθεια για μια φορά. Ξέρω ότι φοβάσαι, αλλά πρέπει να πάμε μαζί τους.",
	"fr": "Je ne sais pas ce que tu veux de moi. Ce n'est pas ta maison et tu dois partir maintenant. On en parlait et il a dit que c'est bien. Qu'est-ce que tu fais ici? Dis-moi la vérité pour une fois. Je sais que tu as peur, mais il faut aller avec eux, c'est la vie.",
	"es": "No sé qué quieres de mí. Esta no es tu casa y tienes que irte ahora. Estábamos hablando de eso y él dijo que está bien. ¿Qué haces aquí? Dime la verdad por una vez. Sé que tienes miedo, pero tenemos que ir con ellos, eso es lo que hay que hacer.",
	"de": "Ich weiß nicht, was du von mir willst. Das ist nicht dein Haus und du musst jetzt gehen. Wir haben darüber geredet und er hat gesagt, dass es in Ordnung ist. Was machst du hier? Sag mir ein Mal die Wahrheit. Ich weiß, dass du Angst hast, aber wir müssen mit ihnen gehen.",
	"ru": "Я не знаю, что ты хочешь от меня. Это не твой дом, и ты должен уйти сейчас. Мы говорили об этом, и он сказал, что все в порядке. Что ты здесь делаешь? Скажи мне правду хоть раз. Я знаю, что ты боишься, но мы должны идти с ними, так и есть.",
}

func srt(text string) string {
	var sb strings.Builder
	words := strings.Fields(text)
	for i := 0; i*8 < len(words); i++ {
		end := (i + 1) * 8
		if end > len(words) {
			end = len(words)
		}
		sb.WriteString(itoa(i+1) + "\n00:00:0" + itoa(i%10) + ",000 --> 00:00:0" + itoa(i%10) + ",900\n<i>" + strings.Join(words[i*8:end], " ") + "</i>\n\n")
	}
	return strings.Repeat(sb.String(), 3)
}

func itoa(i int) string { return strconv.Itoa(i) }

func TestDetectLanguage(t *testing.T) {
	for want, text := range dialogue {
		got, score := detectLanguage(sample(srt(text)))
		if got != want || score < 0.25 {
			t.Errorf("%s: got %q (%.2f)", want, got, score)
		}
	}
	if l, _ := detectLanguage("12345 --> 00:00"); l != "" {
		t.Errorf("no text: %q", l)
	}
}

func TestDecodeCodePages(t *testing.T) {
	// Greek in Windows-1253, the usual way Greek subtitles come.
	enc := encodeCP(srt(dialogue["el"]), codePages["cp1253"])
	text, e, _ := decodeText(enc)
	if e != "cp1253" || !strings.Contains(text, "σπίτι") {
		t.Fatalf("cp1253: %q %q", e, text[:60])
	}
	enc = encodeCP(srt(dialogue["ru"]), codePages["cp1251"])
	if text, e, _ := decodeText(enc); e != "cp1251" || !strings.Contains(text, "знаю") {
		t.Fatalf("cp1251: %q", e)
	}
	enc = encodeCP(srt(dialogue["fr"]), codePages["cp1252"])
	if text, e, _ := decodeText(enc); !strings.Contains(text, "vérité") {
		t.Fatalf("cp1252: %q", e)
	}
	// UTF-16 with a BOM
	u := []byte{0xFF, 0xFE}
	for _, r := range "Hello" {
		u = append(u, byte(r), 0)
	}
	if text, e, _ := decodeText(u); text != "Hello" || e != "utf-16le" {
		t.Fatalf("utf-16: %q %q", text, e)
	}
}

func encodeCP(s string, table *[128]rune) []byte {
	rev := map[rune]byte{}
	for i, r := range table {
		rev[r] = byte(0x80 + i)
	}
	var b []byte
	for _, r := range s {
		if r < 0x80 {
			b = append(b, byte(r))
		} else if c, ok := rev[r]; ok {
			b = append(b, c)
		} else {
			b = append(b, '?')
		}
	}
	return b
}

func TestParseSubName(t *testing.T) {
	base := "Heat (1995) Bluray-1080p"
	cases := []struct {
		name, lang, flags string
		exact             bool
	}{
		{base + ".el.srt", "el", "", true},
		{base + ".en.forced.srt", "en", ".forced", true},
		{base + ".eng.sdh.srt", "en", ".sdh", true},
		{"2_English.srt", "en", "", false},
		{"Greek.srt", "el", "", false},
		{base + ".srt", "", "", false},
		{"Heat.1995.it.was.srt", "", "", false}, // "it" isn't Italian in the middle of a name
		{base + ".en.1.srt", "en", "", true},
	}
	for _, c := range cases {
		l, ex, fl := parseSubName(c.name, base)
		if l != c.lang || fl != c.flags || ex != c.exact {
			t.Errorf("%s: got %q %v %q", c.name, l, ex, fl)
		}
	}
}

func write(t *testing.T, p string, b []byte) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0755)
	if err := os.WriteFile(p, b, 0644); err != nil {
		t.Fatal(err)
	}
}

func list(t *testing.T, dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			r, _ := filepath.Rel(dir, p)
			out = append(out, r)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func TestSortMovie(t *testing.T) {
	dir := t.TempDir()
	base := "Heat (1995) Bluray-1080p"
	video := filepath.Join(dir, base+".mkv")
	write(t, video, []byte("video"))
	write(t, filepath.Join(dir, "greek.srt"), encodeCP(srt(dialogue["el"]), codePages["cp1253"])) // untagged, cp1253
	write(t, filepath.Join(dir, base+".srt"), []byte(srt(dialogue["en"])))                        // untagged English
	write(t, filepath.Join(dir, "Subs", "3_French.srt"), []byte(srt(dialogue["fr"])))             // in Subs/
	write(t, filepath.Join(dir, "Subs", "4_Spanish.srt"), []byte(srt(dialogue["es"])))
	write(t, filepath.Join(dir, "Subs", "5_German.forced.srt"), []byte(srt(dialogue["de"])))
	write(t, filepath.Join(dir, "unknown.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\n♪ ♪\n")) // can't tell

	lines := sortSubtitles(video, true, SubsConfig{Enabled: true, Keep: []string{"el", "en", "fr"}, Others: "delete", UTF8: true})
	got := list(t, dir)
	want := []string{
		base + ".el.srt", base + ".en.srt", base + ".fr.srt", base + ".mkv", base + ".und.srt",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("files:\n%s\nlines:\n%s", strings.Join(got, "\n"), strings.Join(lines, "\n"))
	}
	b, _ := os.ReadFile(filepath.Join(dir, base+".el.srt"))
	if !strings.Contains(string(b), "σπίτι") {
		t.Error("Greek not converted to UTF-8")
	}
	// Running again changes nothing.
	again := sortSubtitles(video, true, SubsConfig{Enabled: true, Keep: []string{"el", "en", "fr"}, Others: "delete", UTF8: true})
	if len(again) != 0 {
		t.Errorf("second run did something: %v", again)
	}
}

func TestSortKeepOthersTagged(t *testing.T) {
	dir := t.TempDir()
	base := "Movie (2020)"
	video := filepath.Join(dir, base+".mkv")
	write(t, video, []byte("v"))
	write(t, filepath.Join(dir, "a.srt"), []byte(srt(dialogue["es"])))
	write(t, filepath.Join(dir, "b.srt"), []byte(srt(dialogue["es"]))) // the same again: a duplicate
	write(t, filepath.Join(dir, "c.srt"), []byte(srt(dialogue["ru"])))
	sortSubtitles(video, true, SubsConfig{Enabled: true, Keep: []string{"el"}, Others: "tag", UTF8: true})
	got := strings.Join(list(t, dir), "|")
	if got != base+".es.srt|"+base+".mkv|"+base+".ru.srt" {
		t.Fatalf("got %s", got)
	}
}

func TestSortEpisodeLeavesOthers(t *testing.T) {
	dir := t.TempDir()
	e1 := "Show - S01E01 - Pilot"
	e2 := "Show - S01E02 - Second"
	write(t, filepath.Join(dir, e1+".mkv"), []byte("v"))
	write(t, filepath.Join(dir, e2+".mkv"), []byte("v"))
	write(t, filepath.Join(dir, e1+".srt"), []byte(srt(dialogue["en"])))
	write(t, filepath.Join(dir, e2+".srt"), []byte(srt(dialogue["fr"])))
	sortSubtitles(filepath.Join(dir, e1+".mkv"), false, SubsConfig{Enabled: true, Keep: []string{"en"}, Others: "delete", UTF8: true})
	got := strings.Join(list(t, dir), "|")
	want := e1 + ".en.srt|" + e1 + ".mkv|" + e2 + ".mkv|" + e2 + ".srt"
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestHookTestEvent(t *testing.T) {
	t.Setenv("radarr_eventtype", "Test")
	if runSubsHook(nil) != 0 {
		t.Fatal("test event failed")
	}
}

func TestSortNeverLosesWhatItShouldKeep(t *testing.T) {
	keepElEn := SubsConfig{Enabled: true, Keep: []string{"el", "en"}, Others: "delete", UTF8: true}

	// Two different English subtitles: the second run keeps both.
	dir := t.TempDir()
	base := "Heat (1995)"
	video := filepath.Join(dir, base+".mkv")
	write(t, video, []byte("v"))
	write(t, filepath.Join(dir, "a.srt"), []byte(srt(dialogue["en"])))
	write(t, filepath.Join(dir, "b.srt"), []byte(srt(dialogue["en"]+" And one more line here.")))
	sortSubtitles(video, true, keepElEn)
	sortSubtitles(video, true, keepElEn)
	if got := strings.Join(list(t, dir), "|"); got != base+".en.1.srt|"+base+".en.srt|"+base+".mkv" {
		t.Fatalf("second English subtitle lost: %s", got)
	}

	// Encodings it can't read: never removed, never rewritten.
	dir = t.TempDir()
	video = filepath.Join(dir, base+".mkv")
	write(t, video, []byte("v"))
	gbk := []byte{}
	for i := 0; i < 400; i++ {
		gbk = append(gbk, 0xC4, 0xE3, 0xBA, 0xC3, ' ') // GBK for 你好
	}
	write(t, filepath.Join(dir, "chinese.srt"), gbk)
	sortSubtitles(video, true, keepElEn)
	b, err := os.ReadFile(filepath.Join(dir, base+".zh.srt")) // named after the file name, bytes untouched
	if err != nil || string(b) != string(gbk) {
		t.Fatalf("GBK subtitle removed or changed: %v %v", list(t, dir), err)
	}

	// UTF-16 without a byte order mark is read as such.
	var u16 []byte
	for _, r := range srt(dialogue["en"]) {
		u16 = append(u16, byte(r), 0)
	}
	if text, enc, ok := decodeText(u16); !ok || enc != "utf-16le" || !strings.Contains(text, "house") {
		t.Fatalf("utf-16 without BOM: %v %q", ok, enc)
	}

	// UTF-8 Greek with one stray byte: left as UTF-8, not "converted".
	mixed := append([]byte(srt(dialogue["el"])), 0x92)
	if _, enc, ok := decodeText(mixed); !ok || enc != "utf-8" {
		t.Fatalf("mostly UTF-8: %q", enc)
	}

	// A language word in the title isn't the subtitle's language.
	dir = t.TempDir()
	base = "The French Dispatch (2021)"
	video = filepath.Join(dir, base+".mkv")
	write(t, video, []byte("v"))
	write(t, filepath.Join(dir, "The.French.Dispatch.2021.1080p.BluRay.forced.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nBonjour.\n"))
	write(t, filepath.Join(dir, "Subs", "The.Italian.Job.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nHello there.\n"))
	sortSubtitles(video, true, keepElEn)
	if got := list(t, dir); len(got) != 3 || !strings.Contains(strings.Join(got, "|"), base+".und.forced.srt") {
		t.Fatalf("removed on a title word: %v", got)
	}

	// Greek written in Latin letters: not confidently anything, kept.
	dir = t.TempDir()
	base = "Movie (2020)"
	video = filepath.Join(dir, base+".mkv")
	write(t, video, []byte("v"))
	greeklish := "Den kserw ti theleis apo mena. Auto den einai to spiti sou kai prepei na fygeis twra. Milousame gi auto kai eipe oti einai entaksei. Ti kaneis edw? Pes mou tin alitheia gia mia fora. Kserw oti fovasai, alla prepei na pame mazi tous."
	write(t, filepath.Join(dir, "x.srt"), []byte(srt(greeklish)))
	sortSubtitles(video, true, keepElEn)
	if len(list(t, dir)) != 2 {
		t.Fatalf("Greeklish removed: %v", list(t, dir))
	}
}

func TestEpisodeNameBoundary(t *testing.T) {
	dir := t.TempDir()
	e1 := "Show - 1"
	write(t, filepath.Join(dir, e1+".mkv"), []byte("v"))
	write(t, filepath.Join(dir, "Show - 10.en.srt"), []byte(srt(dialogue["en"])))
	write(t, filepath.Join(dir, "Show - 1x02.el.srt"), []byte(srt(dialogue["el"])))
	sortSubtitles(filepath.Join(dir, e1+".mkv"), false, SubsConfig{Enabled: true, Keep: []string{"en"}, Others: "delete"})
	if got := strings.Join(list(t, dir), "|"); got != "Show - 1.mkv|Show - 10.en.srt|Show - 1x02.el.srt" {
		t.Fatalf("another episode's subtitles touched: %s", got)
	}
}

func TestOnlyImportEvents(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "M.mkv")
	write(t, video, []byte("v"))
	write(t, filepath.Join(dir, "x.srt"), []byte(srt(dialogue["fr"])))
	t.Setenv("radarr_eventtype", "MovieFileDelete")
	t.Setenv("radarr_moviefile_path", video)
	runSubsHook(nil)
	if len(list(t, dir)) != 2 {
		t.Fatal("acted on a delete event")
	}
}

func TestISO88597NotTakenForCP1253(t *testing.T) {
	text := srt("Άλλο ένα βράδυ. Άκου, δεν ξέρω τι θέλεις από μένα. Αυτό δεν είναι το σπίτι σου και πρέπει να φύγεις τώρα. Άντε, πες μου την αλήθεια για μια φορά. Ξέρω ότι φοβάσαι, αλλά πρέπει να πάμε μαζί τους. Άλλη μια φορά.")
	for _, cp := range []string{"iso8859_7", "cp1253"} {
		got, enc, ok := decodeText(encodeCP(text, codePages[cp]))
		if !ok || !strings.Contains(got, "Άκου") {
			t.Errorf("%s read as %s", cp, enc)
		}
	}
}
