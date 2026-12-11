package main

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Languages subtitles are recognised in: code (ISO 639-1, what Jellyfin and
// Plex read in file names), English name, own name, and the other names
// file names use for them (ISO 639-2 codes, common words).
type language struct {
	Code    string   `json:"code"`
	Name    string   `json:"name"`
	Native  string   `json:"native"`
	aliases []string // lower case
}

var languages = []language{
	{"el", "Greek", "Ελληνικά", []string{"gre", "ell", "greek", "ελληνικα", "ελληνικά", "gr"}},
	{"en", "English", "English", []string{"eng", "english"}},
	{"es", "Spanish", "Español", []string{"spa", "spanish", "español", "espanol", "castellano", "latino"}},
	{"fr", "French", "Français", []string{"fre", "fra", "french", "français", "francais"}},
	{"de", "German", "Deutsch", []string{"ger", "deu", "german", "deutsch"}},
	{"it", "Italian", "Italiano", []string{"ita", "italian", "italiano"}},
	{"pt", "Portuguese", "Português", []string{"por", "portuguese", "português", "portugues", "brazilian", "ptbr", "pt-br"}},
	{"nl", "Dutch", "Nederlands", []string{"dut", "nld", "dutch", "nederlands"}},
	{"sv", "Swedish", "Svenska", []string{"swe", "swedish", "svenska"}},
	{"da", "Danish", "Dansk", []string{"dan", "danish", "dansk"}},
	{"no", "Norwegian", "Norsk", []string{"nor", "nob", "norwegian", "norsk", "nb"}},
	{"fi", "Finnish", "Suomi", []string{"fin", "finnish", "suomi"}},
	{"pl", "Polish", "Polski", []string{"pol", "polish", "polski"}},
	{"cs", "Czech", "Čeština", []string{"cze", "ces", "czech", "čeština", "cestina"}},
	{"sk", "Slovak", "Slovenčina", []string{"slo", "slk", "slovak", "slovenčina", "slovencina"}},
	{"hu", "Hungarian", "Magyar", []string{"hun", "hungarian", "magyar"}},
	{"ro", "Romanian", "Română", []string{"rum", "ron", "romanian", "română", "romana"}},
	{"bg", "Bulgarian", "Български", []string{"bul", "bulgarian", "български"}},
	{"ru", "Russian", "Русский", []string{"rus", "russian", "русский"}},
	{"uk", "Ukrainian", "Українська", []string{"ukr", "ukrainian", "українська"}},
	{"sr", "Serbian", "Српски", []string{"srp", "scc", "serbian", "srpski", "српски"}},
	{"hr", "Croatian", "Hrvatski", []string{"hrv", "scr", "croatian", "hrvatski"}},
	{"sl", "Slovenian", "Slovenščina", []string{"slv", "slovenian", "slovene", "slovenščina"}},
	{"tr", "Turkish", "Türkçe", []string{"tur", "turkish", "türkçe", "turkce"}},
	{"ar", "Arabic", "العربية", []string{"ara", "arabic"}},
	{"fa", "Persian", "فارسی", []string{"per", "fas", "persian", "farsi"}},
	{"he", "Hebrew", "עברית", []string{"heb", "hebrew"}},
	{"zh", "Chinese", "中文", []string{"chi", "zho", "chinese", "chs", "cht", "zh-cn", "zh-tw"}},
	{"ja", "Japanese", "日本語", []string{"jpn", "japanese"}},
	{"ko", "Korean", "한국어", []string{"kor", "korean"}},
	{"th", "Thai", "ไทย", []string{"tha", "thai"}},
	{"vi", "Vietnamese", "Tiếng Việt", []string{"vie", "vietnamese"}},
	{"id", "Indonesian", "Bahasa Indonesia", []string{"ind", "indonesian"}},
	{"ms", "Malay", "Bahasa Melayu", []string{"may", "msa", "malay"}},
	{"hi", "Hindi", "हिन्दी", []string{"hin", "hindi"}},
}

var langByCode = func() map[string]*language {
	m := map[string]*language{}
	for i := range languages {
		m[languages[i].Code] = &languages[i]
	}
	return m
}()

// langFromToken: a code or name in a file name, or "". Two-letter codes are
// accepted only where exact asks for them (the tag right before the
// extension): elsewhere "it" or "no" are ordinary words.
func langFromToken(tok string, exact bool) string {
	t := strings.ToLower(tok)
	if exact {
		if _, ok := langByCode[t]; ok {
			return t
		}
	}
	for i := range languages {
		for _, a := range languages[i].aliases {
			if len(a) <= 2 && !exact {
				continue
			}
			if t == a {
				return languages[i].Code
			}
		}
	}
	return ""
}

// Frequent short words per language written in Latin letters (and the
// Cyrillic ones that share an alphabet); enough to tell them apart in a
// few kilobytes of dialogue.
var stopwords = map[string][]string{
	"en": {"the", "you", "and", "to", "it", "is", "that", "what", "of", "in", "this", "don't", "not", "your", "we", "have", "for", "are", "was", "with", "just", "know"},
	"es": {"que", "de", "no", "la", "el", "es", "en", "lo", "un", "por", "qué", "me", "se", "los", "con", "una", "para", "está", "pero", "eso", "aquí"},
	"fr": {"de", "la", "le", "et", "les", "des", "que", "je", "pas", "vous", "est", "un", "une", "il", "ce", "qui", "ne", "tu", "c'est", "suis", "mais"},
	"de": {"und", "ich", "die", "der", "nicht", "das", "du", "sie", "ist", "es", "zu", "ein", "mit", "was", "den", "auf", "wir", "ja", "haben", "mir", "hier"},
	"it": {"che", "di", "non", "il", "la", "è", "un", "per", "mi", "sono", "io", "ti", "ma", "lo", "cosa", "questo", "una", "ho", "hai", "bene", "qui"},
	"pt": {"que", "não", "de", "o", "a", "e", "é", "um", "você", "eu", "se", "para", "me", "do", "da", "com", "isso", "está", "uma", "aqui", "vamos"},
	"nl": {"de", "het", "een", "ik", "je", "niet", "en", "dat", "is", "van", "wat", "we", "hij", "zijn", "op", "met", "maar", "jij", "hier", "heb"},
	"sv": {"och", "det", "att", "jag", "inte", "är", "en", "du", "på", "som", "har", "vad", "med", "för", "den", "vi", "kan", "här", "mig", "han"},
	"da": {"og", "det", "at", "jeg", "ikke", "er", "en", "du", "på", "som", "har", "hvad", "med", "for", "den", "vi", "kan", "her", "mig", "af"},
	"no": {"og", "det", "å", "jeg", "ikke", "er", "en", "du", "på", "som", "har", "hva", "med", "for", "den", "vi", "kan", "her", "meg", "av"},
	"fi": {"ja", "on", "ei", "se", "että", "minä", "sinä", "mitä", "hän", "olen", "tämä", "mutta", "oli", "kun", "en", "me", "nyt", "jos", "vain", "sen"},
	"pl": {"nie", "i", "to", "się", "w", "na", "że", "jest", "co", "jak", "ja", "z", "do", "mi", "tak", "ale", "mnie", "tu", "czy", "jestem"},
	"cs": {"a", "to", "je", "se", "že", "na", "v", "ne", "jsem", "co", "jak", "by", "ale", "tak", "mi", "tady", "jsi", "už", "být", "s"},
	"sk": {"a", "to", "je", "sa", "že", "na", "v", "nie", "som", "čo", "ako", "by", "ale", "tak", "mi", "tu", "si", "už", "byť", "s"},
	"hu": {"a", "az", "hogy", "nem", "és", "egy", "is", "ez", "van", "mi", "meg", "csak", "de", "én", "te", "már", "itt", "még", "volt", "jó"},
	"ro": {"și", "nu", "de", "că", "a", "în", "e", "să", "ce", "o", "la", "pe", "ești", "sunt", "eu", "tu", "este", "mai", "asta", "aici"},
	"tr": {"bir", "ve", "bu", "ne", "için", "da", "de", "çok", "ben", "sen", "mi", "değil", "var", "o", "ama", "şey", "daha", "beni", "seni", "evet"},
	"hr": {"je", "i", "da", "se", "ne", "u", "to", "su", "na", "što", "sam", "ti", "li", "ali", "mi", "sa", "ovo", "kako", "nije", "smo"},
	"sl": {"je", "in", "da", "se", "ne", "v", "to", "so", "na", "kaj", "sem", "ti", "pa", "ki", "si", "bi", "tako", "ja", "zdaj", "mi"},
	"id": {"yang", "dan", "tidak", "ini", "itu", "aku", "kau", "ada", "di", "ke", "apa", "kita", "saya", "kamu", "akan", "dia", "untuk", "dengan", "ya", "bisa"},
	"ms": {"yang", "dan", "tidak", "ini", "itu", "aku", "kau", "ada", "di", "ke", "apa", "kita", "saya", "awak", "akan", "dia", "untuk", "dengan", "ya", "boleh"},
	"vi": {"không", "là", "và", "tôi", "có", "của", "anh", "cô", "một", "này", "được", "đi", "em", "người", "những", "ông", "đó", "cho", "với", "rồi"},
	"el": {"και", "το", "να", "δεν", "που", "τι", "είναι", "θα", "με", "μου", "σου", "η", "ο", "για", "αυτό", "εδώ", "ότι", "τα", "στο", "μια", "τον", "την"},
	"he": {"את", "לא", "זה", "אני", "של", "מה", "על", "הוא", "אתה", "יש", "לי", "עם", "כן", "אבל", "היא", "כל", "אם", "רק", "אנחנו", "לך"},
	"ar": {"في", "من", "على", "أن", "لا", "ما", "هذا", "هل", "أنا", "هو", "أنت", "إلى", "كان", "لم", "عن", "مع", "يا", "هذه", "لقد", "لك"},
	"fa": {"و", "در", "به", "از", "که", "این", "را", "با", "است", "من", "تو", "چه", "یک", "نه", "آن", "او", "ما", "هم", "برای", "اینجا"},
	"ru": {"и", "не", "в", "что", "я", "ты", "на", "это", "он", "с", "как", "мы", "вы", "так", "но", "его", "все", "нет", "да", "меня"},
	"uk": {"і", "не", "в", "що", "я", "ти", "на", "це", "він", "з", "як", "ми", "ви", "так", "але", "його", "все", "ні", "та", "мене"},
	"bg": {"и", "не", "в", "че", "аз", "ти", "на", "това", "той", "с", "как", "ние", "вие", "така", "но", "да", "се", "е", "ще", "мен"},
	"sr": {"и", "не", "у", "да", "ја", "ти", "на", "то", "он", "с", "како", "ми", "ви", "тако", "али", "је", "се", "сам", "што", "ли"},
}

var nonLatin = map[string]bool{"ru": true, "uk": true, "bg": true, "sr": true, "el": true, "he": true, "ar": true, "fa": true}

var stopSets = func() map[string]map[string]bool {
	m := map[string]map[string]bool{}
	for l, ws := range stopwords {
		s := map[string]bool{}
		for _, w := range ws {
			s[w] = true
		}
		m[l] = s
	}
	return m
}()

// detectLanguage guesses the language of subtitle text. score: 0 (no idea)
// to 1 (sure).
func detectLanguage(text string) (lang string, score float64) {
	var latin, greek, cyr, arabic, persian, hebrew, han, kana, hangul, thai, deva, total int
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		total++
		switch {
		case unicode.Is(unicode.Greek, r):
			greek++
		case unicode.Is(unicode.Cyrillic, r):
			cyr++
		case unicode.Is(unicode.Arabic, r):
			arabic++
			if strings.ContainsRune("پچژگکی", r) {
				persian++
			}
		case unicode.Is(unicode.Hebrew, r):
			hebrew++
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			kana++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.Is(unicode.Hangul, r):
			hangul++
		case unicode.Is(unicode.Thai, r):
			thai++
		case unicode.Is(unicode.Devanagari, r):
			deva++
		case unicode.Is(unicode.Latin, r):
			latin++
		}
	}
	if total < 40 {
		return "", 0
	}
	share := func(n int) float64 { return float64(n) / float64(total) }
	switch {
	case share(greek) > 0.5:
		// Checked against Greek words too: another code page read as
		// Greek also gives Greek letters.
		if _, s := byStopwords(text, []string{"el"}); s > 0 {
			return "el", share(greek) * s
		}
		return "el", share(greek) * 0.3
	case share(hebrew) > 0.5:
		return "he", share(hebrew) * wordCheck(text, "he")
	case share(thai) > 0.5:
		return "th", share(thai)
	case share(hangul) > 0.3:
		return "ko", share(hangul)
	case share(kana) > 0.1:
		return "ja", share(kana + han)
	case share(han) > 0.4:
		return "zh", share(han)
	case share(deva) > 0.5:
		return "hi", share(deva)
	case share(arabic) > 0.5:
		if float64(persian) > 0.03*float64(arabic) {
			return "fa", share(arabic) * wordCheck(text, "fa")
		}
		return "ar", share(arabic) * wordCheck(text, "ar")
	case share(cyr) > 0.5:
		l, s := byStopwords(text, []string{"ru", "uk", "bg", "sr"})
		if l == "" {
			// Letters only some of them use.
			switch {
			case strings.ContainsAny(text, "їєі"):
				return "uk", share(cyr) * 0.45
			case strings.ContainsAny(text, "ђћџљњ"):
				return "sr", share(cyr) * 0.45
			case strings.ContainsAny(text, "ыэ"):
				return "ru", share(cyr) * 0.45
			}
			return "ru", share(cyr) * 0.3
		}
		return l, share(cyr) * s
	case share(latin) > 0.5:
		var cands []string
		for l := range stopwords {
			if !nonLatin[l] {
				cands = append(cands, l)
			}
		}
		l, s := byStopwords(text, cands)
		return l, share(latin) * s
	}
	return "", 0
}

// wordCheck: 1 when the text has the language's frequent words, 0.3 when
// not (letters of the right alphabet alone: another code page could give
// those too).
func wordCheck(text, lang string) float64 {
	if _, s := byStopwords(text, []string{lang}); s > 0 {
		return 0.5 + s/2
	}
	return 0.3
}

// byStopwords: the language whose frequent words appear most often, and how
// clearly it wins (0..1).
func byStopwords(text string, cands []string) (string, float64) {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(unicode.IsLetter(r) || r == '\'' || r == '’')
	})
	if len(words) < 20 {
		return "", 0
	}
	hits := map[string]int{}
	for _, w := range words {
		w = strings.ReplaceAll(w, "’", "'")
		for _, l := range cands {
			if stopSets[l][w] {
				hits[l]++
			}
		}
	}
	best, second := "", ""
	for _, l := range cands {
		if best == "" || hits[l] > hits[best] || (hits[l] == hits[best] && l < best) {
			best, second = l, best
		} else if second == "" || hits[l] > hits[second] {
			second = l
		}
	}
	if best == "" || hits[best] < 8 {
		return "", 0
	}
	ratio := float64(hits[best]) / float64(len(words)) // around 0.3 for real dialogue
	margin := 1.0
	if second != "" && hits[second] > 0 {
		margin = 1 - float64(hits[second])/float64(hits[best])
	}
	s := ratio * 3
	if s > 1 {
		s = 1
	}
	s *= 0.5 + margin/2
	if s < 0.15 {
		return "", 0
	}
	return best, s
}

// ---- Reading subtitle files in whatever encoding they came in ----------------

// decodeText returns the file as text, the encoding it was in ("utf-8"
// when nothing needs converting), and whether it could be read at all: an
// encoding it can't tell is left alone, never rewritten.
func decodeText(b []byte) (string, string, bool) {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return string(b[3:]), "utf-8-bom", true
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return decodeUTF16(b[2:], false), "utf-16le", true
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		return decodeUTF16(b[2:], true), "utf-16be", true
	}
	// UTF-16 without a byte order mark: every other byte is zero.
	if len(b) >= 64 {
		var even, odd int
		n := len(b)
		if n > 4096 {
			n = 4096
		}
		for i := 0; i < n; i++ {
			if b[i] == 0 {
				if i%2 == 0 {
					even++
				} else {
					odd++
				}
			}
		}
		switch {
		case odd > n/4 && even < n/50:
			return decodeUTF16(b, false), "utf-16le", true
		case even > n/4 && odd < n/50:
			return decodeUTF16(b, true), "utf-16be", true
		}
	}
	if utf8.Valid(b) {
		return string(b), "utf-8", true
	}
	// UTF-8 with a stray byte or two: read as UTF-8, left as it is.
	bad, multi := 0, 0
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size == 1 {
			bad++
		} else if size > 1 {
			multi++
		}
		i += size
	}
	if multi > 0 && bad*100 < multi {
		return strings.ToValidUTF8(string(b), "\uFFFD"), "utf-8", true
	}
	// A single-byte code page: the one whose text reads most like a language,
	// and only when it reads like one clearly.
	bestText, bestEnc, bestScore := "", "", -1.0
	for _, enc := range []string{"cp1253", "cp1252", "cp1250", "cp1251", "cp1254", "cp1257", "cp1256", "cp1255", "iso8859_7", "iso8859_2"} {
		t := decodeCodePage(b, codePages[enc])
		_, s := detectLanguage(sample(t))
		s -= 0.001 * float64(strings.Count(t, "\uFFFD"))
		// cp1253 and ISO-8859-7 differ in a few places (Ά): a stray ¶ or
		// quote right before a letter means the other one.
		s -= 0.01 * float64(beforeLetter(t, '¶')+beforeLetter(t, '΅')+beforeLetter(t, '’'))
		if s > bestScore {
			bestText, bestEnc, bestScore = t, enc, s
		}
	}
	// Letters of an alphabet alone (no frequent words) score under 0.5:
	// not enough to rewrite a file.
	if bestScore < 0.5 {
		return "", "", false
	}
	return bestText, bestEnc, true
}

// beforeLetter counts r followed straight away by a Greek letter.
func beforeLetter(t string, r rune) int {
	n := 0
	prev := rune(0)
	for _, c := range t {
		if prev == r && unicode.Is(unicode.Greek, c) && unicode.IsLetter(c) {
			n++
		}
		prev = c
	}
	return n
}

func decodeCodePage(b []byte, table *[128]rune) string {
	var sb strings.Builder
	sb.Grow(len(b) * 2)
	for _, c := range b {
		if c < 0x80 {
			sb.WriteByte(c)
		} else {
			sb.WriteRune(table[c-0x80])
		}
	}
	return sb.String()
}

func decodeUTF16(b []byte, bigEndian bool) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if bigEndian {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		} else {
			u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
		}
	}
	return string(utf16.Decode(u))
}

// sample: the dialogue of the first part of a subtitle file, without
// numbers, timings and formatting tags.
func sample(t string) string {
	if len(t) > 12000 {
		t = t[:12000]
	}
	var sb strings.Builder
	for _, line := range strings.Split(t, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "-->") || isAllDigits(line) {
			continue
		}
		if strings.HasPrefix(line, "Dialogue:") { // .ass/.ssa: the text is after the 9th comma
			if parts := strings.SplitN(line, ",", 10); len(parts) == 10 {
				line = parts[9]
			}
		} else if strings.HasPrefix(line, "[") || strings.Contains(line, ": ") && strings.HasPrefix(line, "Style") {
			continue
		}
		sb.WriteString(stripTags(line))
		sb.WriteByte('\n')
	}
	return sb.String()
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func stripTags(s string) string {
	var sb strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '<', '{':
			depth++
		case '>', '}':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				sb.WriteRune(r)
			}
		}
	}
	return sb.String()
}
