package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The subtitle script for Radarr and Sonarr (Settings → Connect → Custom
// Script, On Import and On Upgrade). After an import it looks at the
// subtitles that came with the file: the languages chosen in the settings
// are renamed so Jellyfin and Plex match them to the video
// (Movie.el.srt, Movie.en.forced.srt), the others are removed or tagged,
// and text in old code pages is rewritten as UTF-8. A language it can't
// recognise is never removed: it is kept as Movie.und.srt.

var subExts = map[string]bool{".srt": true, ".ass": true, ".ssa": true, ".vtt": true}

var videoExts = map[string]bool{".mkv": true, ".mp4": true, ".avi": true, ".m4v": true, ".mov": true, ".wmv": true, ".ts": true, ".m2ts": true, ".webm": true, ".mpg": true, ".mpeg": true}

func runSubsHook(args []string) int {
	ev := firstEnv("radarr_eventtype", "sonarr_eventtype")
	if strings.EqualFold(ev, "Test") {
		fmt.Println("Transmissionist: subtitle script ready")
		return 0
	}
	if ev != "" && !strings.EqualFold(ev, "Download") {
		return 0 // only imports and upgrades (both are "Download")
	}
	video, movie := "", true
	switch {
	case os.Getenv("radarr_moviefile_path") != "":
		video = os.Getenv("radarr_moviefile_path")
	case os.Getenv("radarr_movie_path") != "" && os.Getenv("radarr_moviefile_relativepath") != "":
		video = filepath.Join(os.Getenv("radarr_movie_path"), os.Getenv("radarr_moviefile_relativepath"))
	case os.Getenv("sonarr_episodefile_path") != "":
		video, movie = os.Getenv("sonarr_episodefile_path"), false
	case os.Getenv("sonarr_series_path") != "" && os.Getenv("sonarr_episodefile_relativepath") != "":
		video, movie = filepath.Join(os.Getenv("sonarr_series_path"), os.Getenv("sonarr_episodefile_relativepath")), false
	case len(args) > 0:
		// By hand: transmissionist subs <video file> [--episode]
		video = args[0]
		for _, a := range args[1:] {
			if a == "--episode" {
				movie = false
			}
		}
	}
	if video == "" {
		// Events without a file (grab, health, rename): nothing to do.
		return 0
	}
	hc, ok := loadHookConfig()
	if !ok {
		fmt.Println("Transmissionist: settings not found; subtitles left as they are")
		return 0
	}
	if !hc.Enabled {
		return 0
	}
	lines := sortSubtitles(video, movie, hc.SubsConfig)
	for _, l := range lines {
		fmt.Println("Transmissionist: " + l)
	}
	reportHook(hc.Port, video, lines)
	return 0 // never fails the import
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func loadHookConfig() (hookConfig, bool) {
	var hc hookConfig
	if b, err := os.ReadFile(subsCopyPath()); err == nil && json.Unmarshal(b, &hc) == nil {
		return hc, true
	}
	// Radarr in a container, say: ask the gateway.
	base := envOr("TRANSMISSIONIST_URL", "http://127.0.0.1:9092")
	cl := &http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Get(strings.TrimRight(base, "/") + "/transmissionist/hook/config")
	if err != nil {
		return hc, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&hc) != nil {
		return hc, false
	}
	return hc, true
}

func reportHook(port int, video string, lines []string) {
	if port == 0 {
		port = 9092
	}
	base := envOr("TRANSMISSIONIST_URL", fmt.Sprintf("http://127.0.0.1:%d", port))
	b, _ := json.Marshal(map[string]any{"video": video, "lines": lines})
	cl := &http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Post(strings.TrimRight(base, "/")+"/transmissionist/hook/report", "application/json", bytes.NewReader(b))
	if err == nil {
		resp.Body.Close()
	}
}

type subFile struct {
	path string
	name string // file name
}

// sortSubtitles handles the subtitles of one video. movie: the folder is
// the movie's own, so every subtitle in it (and in a Subs folder) belongs to
// it; otherwise (an episode in a season folder) only those named after it.
func sortSubtitles(video string, movie bool, sc SubsConfig) []string {
	dir := filepath.Dir(video)
	base := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video))
	var out []string

	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{fmt.Sprintf("can't read %s: %v", dir, err)}
	}
	// Other videos in the folder (extras, other episodes): their subtitles
	// are left alone.
	var otherBases []string
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if !e.IsDir() && videoExts[ext] {
			if b := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())); b != base {
				otherBases = append(otherBases, b)
			}
		}
	}
	belongsElsewhere := func(name string) bool {
		for _, ob := range otherBases {
			if namedAfter(name, ob) && (len(ob) > len(base) || !namedAfter(name, base)) {
				return true
			}
		}
		return false
	}

	var files []subFile
	var subDirs []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if strings.EqualFold(name, "subs") || strings.EqualFold(name, "subtitles") {
				subDirs = append(subDirs, filepath.Join(dir, name))
			}
			continue
		}
		if !subExts[strings.ToLower(filepath.Ext(name))] || belongsElsewhere(name) {
			continue
		}
		if movie || namedAfter(name, base) {
			files = append(files, subFile{filepath.Join(dir, name), name})
		}
	}
	// Subs folders: Subs/*.srt for a movie, Subs/<episode>/*.srt for an episode.
	for _, sd := range subDirs {
		filepath.WalkDir(sd, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(sd, p)
			if strings.Count(rel, string(filepath.Separator)) > 1 {
				return nil
			}
			if !subExts[strings.ToLower(filepath.Ext(p))] {
				return nil
			}
			if !movie && !namedAfter(rel, base) {
				return nil
			}
			files = append(files, subFile{p, d.Name()})
			return nil
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })

	keep := map[string]bool{}
	for _, l := range sc.Keep {
		keep[l] = true
	}
	for _, f := range files {
		if line := sortOne(f, dir, base, sc, keep); line != "" {
			out = append(out, line)
		}
	}
	// A Subs folder that is now empty goes too.
	for _, sd := range subDirs {
		removeEmptyDirs(sd)
	}
	if len(files) == 0 {
		out = append(out, "no subtitles next to "+filepath.Base(video))
	}
	return out
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// namedAfter: the name starts with base as a whole word ("Show - 1.en.srt"
// is named after "Show - 1", "Show - 10.en.srt" isn't).
func namedAfter(name, base string) bool {
	if !hasPrefixFold(name, base) {
		return false
	}
	if len(name) == len(base) {
		return true
	}
	return strings.ContainsRune(". -_[(", rune(name[len(base)]))
}

func sortOne(f subFile, dir, base string, sc SubsConfig, keep map[string]bool) string {
	raw, err := os.ReadFile(f.path)
	if err != nil {
		return fmt.Sprintf("%s: can't read it (%v)", f.name, err)
	}
	if len(raw) > 20<<20 {
		return f.name + ": too large for a subtitle, left alone"
	}
	ext := strings.ToLower(filepath.Ext(f.name))
	nameLang, exactTag, flags := parseSubName(f.name, base)
	text, enc, readable := decodeText(raw)
	textLang, score := "", 0.0
	if readable {
		textLang, score = detectLanguage(sample(text))
	}

	// What it is, and how sure that is. Only a sure answer may remove a
	// file: the tag right before the extension, or the text itself read
	// clearly. A word in the name alone, or a weak reading, only names it.
	lang, sure := "und", false
	switch {
	case exactTag && nameLang != "" && (textLang == "" || textLang == nameLang || score < 0.35):
		lang, sure = nameLang, true
	case exactTag && nameLang != "" && score < 0.6:
		// The tag says one language, the text leans to another: kept under
		// the tag's name, never removed on it.
		lang = nameLang
	case textLang != "" && score >= 0.6:
		lang, sure = textLang, true
	case textLang != "" && score >= 0.35 && (nameLang == "" || nameLang == textLang):
		lang = textLang
	case nameLang != "" && (textLang == "" || textLang == nameLang):
		lang = nameLang
	}
	langName := lang
	if l, ok := langByCode[lang]; ok {
		langName = l.Name
	}

	if sure && lang != "und" && len(keep) > 0 && !keep[lang] && sc.Others != "tag" {
		if err := os.Remove(f.path); err != nil {
			return fmt.Sprintf("%s (%s): couldn't remove it (%v)", f.name, langName, err)
		}
		return fmt.Sprintf("%s (%s): removed", f.name, langName)
	}

	content := raw
	converted := false
	if sc.UTF8 && readable && enc != "utf-8" && enc != "utf-8-bom" {
		content = []byte(text)
		converted = true
	}
	target := filepath.Join(dir, base+"."+lang+flags+ext)
	if target != f.path {
		for i := 1; ; i++ {
			if target == f.path {
				break // already under one of the names it would get
			}
			existing, err := os.ReadFile(target)
			if err != nil {
				break
			}
			if bytes.Equal(existing, content) {
				os.Remove(f.path)
				return fmt.Sprintf("%s (%s): same as %s, removed", f.name, langName, filepath.Base(target))
			}
			if i > 50 {
				return f.name + ": too many copies, left alone"
			}
			target = filepath.Join(dir, fmt.Sprintf("%s.%s%s.%d%s", base, lang, flags, i, ext))
		}
	}
	if target == f.path && !converted {
		return ""
	}
	if converted {
		if err := writeFileAtomic(target, content, 0644); err != nil {
			return fmt.Sprintf("%s: couldn't write %s (%v)", f.name, filepath.Base(target), err)
		}
		if target != f.path {
			os.Remove(f.path)
		}
	} else if err := os.Rename(f.path, target); err != nil {
		return fmt.Sprintf("%s: couldn't rename it (%v)", f.name, err)
	}
	what := "kept as " + filepath.Base(target)
	if target == f.path {
		what = "kept"
	}
	if converted {
		what += ", converted from " + enc + " to UTF-8"
	}
	return fmt.Sprintf("%s (%s): %s", f.name, langName, what)
}

// parseSubName reads the language and flags a subtitle's name gives.
// exact: the name ends in a language code right before the extension (or
// before .forced/.sdh), which is trusted more than a word in the name.
func parseSubName(name, base string) (lang string, exact bool, flags string) {
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	rest := stem
	if hasPrefixFold(stem, base) {
		rest = stem[len(base):]
	}
	toks := strings.FieldsFunc(rest, func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == ' ' || r == '(' || r == ')' || r == '[' || r == ']'
	})
	var forced, sdh bool
	for len(toks) > 0 {
		t := strings.ToLower(toks[len(toks)-1])
		if t == "forced" || t == "foreign" {
			forced = true
		} else if t == "sdh" || t == "hi" || t == "cc" {
			sdh = true
		} else if isAllDigits(t) && len(t) <= 2 {
			// a copy number: Movie.en.1.srt
		} else {
			break
		}
		toks = toks[:len(toks)-1]
	}
	if forced {
		flags += ".forced"
	}
	if sdh {
		flags += ".sdh"
	}
	if len(toks) > 0 {
		last := toks[len(toks)-1]
		if l := langFromToken(last, true); l != "" && namedAfter(stem, base) {
			return l, true, flags
		}
	}
	// Words of the movie's own title don't count ("The French Dispatch").
	inTitle := map[string]bool{}
	for _, t := range strings.FieldsFunc(strings.ToLower(base), func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == ' ' || r == '(' || r == ')' || r == '[' || r == ']'
	}) {
		inTitle[t] = true
	}
	for i := len(toks) - 1; i >= 0; i-- {
		if inTitle[strings.ToLower(toks[i])] {
			continue
		}
		if l := langFromToken(toks[i], false); l != "" {
			return l, false, flags
		}
	}
	return "", false, flags
}

func removeEmptyDirs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			removeEmptyDirs(filepath.Join(dir, e.Name()))
		}
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		os.Remove(dir)
	}
}
