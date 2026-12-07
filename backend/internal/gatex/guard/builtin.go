package guard

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// builtinSpan is a byte range in the original text.
type builtinSpan struct {
	Start, End int
}

// Byte classes used by the boundary checks. A recogniser that ignores its
// neighbours turns "138001380001" into a phone number and "abc@example.comx"
// into an address, so every candidate is rejected when the byte just outside
// the match belongs to the same token class.
const (
	asciiDigits = "0123456789"
	asciiAlnum  = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	// emailLocalBytes is the local-part alphabet: an address glued to one more
	// of these bytes is a longer address, not this one.
	emailLocalBytes = asciiAlnum + "._%+-"
	// emailRightBytes is what may not follow an address. A dot is deliberately
	// absent because prose ends a sentence with one.
	emailRightBytes = asciiAlnum + "-"
	// secretTokenBytes is the alphabet of an API key or token.
	secretTokenBytes = asciiAlnum + "_-"
)

// The recognisers are pre-compiled package variables. RE2 runs in linear time
// on the input length, so a hostile request cannot turn one of them into a
// backtracking bomb; a hand-written scanner would have to re-earn that
// guarantee, which is why there is none here.
var (
	// phoneCNRe is a mainland mobile number: 11 digits, 1 then 3-9.
	phoneCNRe = regexp.MustCompile(`1[3-9][0-9]{9}`)

	// idCardCNRe is the 18-character shape of a resident identity card. The
	// checksum and the calendar date are verified separately: the shape alone
	// accepts 1 in 11 random 18-digit strings.
	idCardCNRe = regexp.MustCompile(
		`[1-9][0-9]{5}(?:19|20)[0-9]{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12][0-9]|3[01])[0-9]{3}[0-9Xx]`)

	// bankCardRe is any run of 13-19 digits. Luhn, the all-same rejection and
	// the timestamp rejection are applied afterwards.
	bankCardRe = regexp.MustCompile(`[0-9]{13,19}`)

	// emailRe is local@label(.label)+tld. The local part is capped at 64 bytes
	// and the TLD at 24 letters, both per RFC 5321 practice.
	emailRe = regexp.MustCompile(
		`[A-Za-z0-9._%+-]{1,64}@(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,24}`)

	// privateKeyBeginRe and privateKeyEndRe are case-sensitive on purpose: PEM
	// armour is upper-case, and a lower-case lookalike is prose about PEM.
	privateKeyBeginRe = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]{0,32}PRIVATE KEY-----`)
	privateKeyEndRe   = regexp.MustCompile(`-----END [A-Z0-9 ]{0,32}PRIVATE KEY-----`)

	// cloudAKSKPatterns are the fixed-shape credentials. Each one is anchored on
	// a vendor prefix that is long enough to keep the false-positive rate low.
	cloudAKSKPatterns = []*regexp.Regexp{
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),                        // AWS long-term
		regexp.MustCompile(`ASIA[0-9A-Z]{16}`),                        // AWS temporary
		regexp.MustCompile(`LTAI[A-Za-z0-9]{16,24}`),                  // Alibaba Cloud
		regexp.MustCompile(`AKID[A-Za-z0-9]{32}`),                     // Tencent Cloud
		regexp.MustCompile(`(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}`), // GitHub
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{22,255}`),         // GitHub fine-grained
		regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,64}`),              // GitLab
	}

	// openAIStyleKeyRe is the sk- family. Its shape is not enough: a placeholder
	// such as "sk-xxxxxxxx..." has exactly the length of a real key, so the
	// entropy test below is what separates the two.
	openAIStyleKeyRe = regexp.MustCompile(`sk-(?:proj-|ant-api03-)?[A-Za-z0-9_-]{32,160}`)
)

// openAIStylePrefixes are the fixed prefixes of the sk- family, longest first.
// They are stripped before the entropy test: the prefix is not secret material
// and would only dilute the measurement.
var openAIStylePrefixes = []string{"sk-proj-", "sk-ant-api03-", "sk-"}

const (
	// privateKeyEndWindow bounds the search for the matching END marker. A real
	// PEM block is far smaller; a larger window would let one stray BEGIN drag
	// the span across most of the request.
	privateKeyEndWindow = 16 << 10
	// privateKeyBareWindow bounds the span of an unterminated block, so a
	// truncated key still gets masked without swallowing the whole text.
	privateKeyBareWindow = 4 << 10
)

// detectBuiltin runs one recogniser over the original text. It returns byte
// ranges, never rune indices: the caller masks the original bytes.
//
// The spans come back ordered by start offset and free of exact duplicates, so
// the caller can merge them with the keyword and regex hits without sorting.
func detectBuiltin(code DetectorCode, text string) []builtinSpan {
	if text == "" {
		return nil
	}
	var spans []builtinSpan
	switch code {
	case DetectorCodePhoneCN:
		spans = detectPhoneCN(text)
	case DetectorCodeIDCardCN:
		spans = detectIDCardCN(text)
	case DetectorCodeBankCard:
		spans = detectBankCard(text)
	case DetectorCodeEmail:
		spans = detectEmail(text)
	case DetectorCodePrivateKey:
		spans = detectPrivateKey(text)
	case DetectorCodeCloudAKSK:
		spans = detectCloudAKSK(text)
	case DetectorCodeUSCCCN:
		spans = detectUSCCCN(text)
	case DetectorCodeJWTToken:
		spans = detectJWTToken(text)
	case DetectorCodeDBConnURI:
		spans = detectDBConnURI(text)
	case DetectorCodeInternalIP:
		spans = detectInternalIP(text)
	case DetectorCodeCNPlate:
		spans = detectCNPlate(text)
	case DetectorCodeCNTravelID:
		spans = detectCNTravelID(text)
	default:
		// An unknown code matches nothing. The rule store refuses to bind one,
		// so this is only reachable from a hand-built snapshot.
		return nil
	}
	return sortSpans(spans)
}

// boundedBy reports whether text[start:end] is not glued to a neighbouring byte
// that belongs to the same token class.
func boundedBy(text string, start, end int, leftSet, rightSet string) bool {
	if start > 0 && strings.IndexByte(leftSet, text[start-1]) >= 0 {
		return false
	}
	if end < len(text) && strings.IndexByte(rightSet, text[end]) >= 0 {
		return false
	}
	return true
}

// sortSpans orders spans by start offset and drops exact duplicates. Two
// patterns of the same detector can land on the same range; the caller must not
// see the same hit twice.
func sortSpans(spans []builtinSpan) []builtinSpan {
	if len(spans) < 2 {
		return spans
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start < spans[j].Start
		}
		return spans[i].End < spans[j].End
	})
	out := spans[:1]
	for _, s := range spans[1:] {
		if s == out[len(out)-1] {
			continue
		}
		out = append(out, s)
	}
	return out
}

// detectPhoneCN finds mainland mobile numbers.
func detectPhoneCN(text string) []builtinSpan {
	var out []builtinSpan
	for _, m := range phoneCNRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], asciiDigits, asciiDigits) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// idCardWeights and idCardCheckCodes are the GB 11643 ISO 7064 Mod 11-2
// checksum: the first 17 digits are weighted, summed, and the remainder indexes
// the check character.
var idCardWeights = [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}

const idCardCheckCodes = "10X98765432"

// detectIDCardCN finds resident identity card numbers that pass both the
// checksum and the calendar date.
func detectIDCardCN(text string) []builtinSpan {
	var out []builtinSpan
	for _, m := range idCardCNRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], asciiAlnum, asciiAlnum) {
			continue
		}
		if !validIDCardCN(text[m[0]:m[1]]) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// validIDCardCN verifies the check character and the birth date of an
// 18-character identity card number.
func validIDCardCN(s string) bool {
	if len(s) != 18 {
		return false
	}
	sum := 0
	for i := 0; i < 17; i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
		sum += int(c-'0') * idCardWeights[i]
	}
	want := idCardCheckCodes[sum%11]
	got := s[17]
	if got == 'x' {
		got = 'X'
	}
	if got != want {
		return false
	}
	return validCalendarDate(s[6:14])
}

// validCalendarDate reports whether yyyymmdd is a real date. time.Date
// normalises an impossible day (30 February becomes 2 March), so a round trip
// rejects it without a leap-year table of our own.
func validCalendarDate(yyyymmdd string) bool {
	if len(yyyymmdd) != 8 {
		return false
	}
	y, err := strconv.Atoi(yyyymmdd[0:4])
	if err != nil {
		return false
	}
	m, err := strconv.Atoi(yyyymmdd[4:6])
	if err != nil {
		return false
	}
	d, err := strconv.Atoi(yyyymmdd[6:8])
	if err != nil {
		return false
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return t.Year() == y && int(t.Month()) == m && t.Day() == d
}

// detectBankCard finds card numbers that pass Luhn and are not obviously
// something else.
func detectBankCard(text string) []builtinSpan {
	var out []builtinSpan
	for _, m := range bankCardRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], asciiDigits, asciiDigits) {
			continue
		}
		digits := text[m[0]:m[1]]
		// A run of one repeated digit is a placeholder or a test value, never a
		// card number.
		if allSameByte(digits) {
			continue
		}
		// A 14-digit run starting with 19 or 20 is the shape of a
		// YYYYMMDDHHMMSS timestamp, which is far more common in logs and
		// payloads than a 14-digit card.
		if looksLikeTimestamp(digits) {
			continue
		}
		if !luhnValid(digits) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// allSameByte reports whether every byte of s is the same.
func allSameByte(s string) bool {
	if s == "" {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] != s[0] {
			return false
		}
	}
	return true
}

// looksLikeTimestamp reports whether digits has the YYYYMMDDHHMMSS shape.
func looksLikeTimestamp(digits string) bool {
	if len(digits) != 14 {
		return false
	}
	return strings.HasPrefix(digits, "19") || strings.HasPrefix(digits, "20")
}

// luhnValid is the Luhn mod-10 check, walking from the rightmost digit.
func luhnValid(digits string) bool {
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

// detectEmail finds mail addresses.
func detectEmail(text string) []builtinSpan {
	var out []builtinSpan
	for _, m := range emailRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], emailLocalBytes, emailRightBytes) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// detectPrivateKey finds PEM private key blocks. The span covers the whole
// block when the END marker is close enough, because masking only the header
// would leave the key material in the request.
func detectPrivateKey(text string) []builtinSpan {
	var out []builtinSpan
	covered := 0
	for _, m := range privateKeyBeginRe.FindAllStringIndex(text, -1) {
		if m[0] < covered {
			// A BEGIN inside a block already covered is part of that block's
			// body, not a second key.
			continue
		}
		start, headerEnd := m[0], m[1]
		var end int

		windowEnd := headerEnd + privateKeyEndWindow
		if windowEnd > len(text) {
			windowEnd = len(text)
		}
		if loc := privateKeyEndRe.FindStringIndex(text[headerEnd:windowEnd]); loc != nil {
			end = headerEnd + loc[1]
		} else {
			// Unterminated or truncated: cover a bounded tail so the body is
			// still masked, and stop at the first blank line because that is
			// where the key material ends in practice.
			end = headerEnd + privateKeyBareWindow
			if end > len(text) {
				end = len(text)
			}
			if cut := blankLineIndex(text[headerEnd:end]); cut >= 0 {
				end = headerEnd + cut + 1
			}
		}
		covered = end
		out = append(out, builtinSpan{Start: start, End: end})
	}
	return out
}

// blankLineIndex returns the offset of the newline that ends the last non-empty
// line of s, or -1 when s has no blank line.
func blankLineIndex(s string) int {
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '\n' {
			continue
		}
		if s[i+1] == '\n' {
			return i
		}
		if s[i+1] == '\r' && i+2 < len(s) && s[i+2] == '\n' {
			return i
		}
	}
	return -1
}

// detectCloudAKSK finds cloud and source-host access keys.
func detectCloudAKSK(text string) []builtinSpan {
	var out []builtinSpan
	for _, re := range cloudAKSKPatterns {
		for _, m := range re.FindAllStringIndex(text, -1) {
			if !boundedBy(text, m[0], m[1], secretTokenBytes, secretTokenBytes) {
				continue
			}
			out = append(out, builtinSpan{Start: m[0], End: m[1]})
		}
	}
	for _, m := range openAIStyleKeyRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], secretTokenBytes, secretTokenBytes) {
			continue
		}
		if !looksRandom(text[m[0]:m[1]]) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// looksRandom applies the entropy gate to an sk- style key. A real key is
// drawn from a large alphabet, so it carries well over 3.5 bits per byte and
// uses many distinct characters; "sk-xxxxxxxx..." carries none.
func looksRandom(token string) bool {
	body := token
	for _, p := range openAIStylePrefixes {
		if strings.HasPrefix(body, p) {
			body = body[len(p):]
			break
		}
	}
	if body == "" {
		return false
	}
	return shannonEntropy(body) >= 3.5 && distinctBytes(body) >= 8
}

// shannonEntropy returns the Shannon entropy of s in bits per byte.
func shannonEntropy(s string) float64 {
	if s == "" {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	var h float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}

// distinctBytes counts the distinct byte values in s.
func distinctBytes(s string) int {
	var seen [256]bool
	n := 0
	for i := 0; i < len(s); i++ {
		if seen[s[i]] {
			continue
		}
		seen[s[i]] = true
		n++
	}
	return n
}

// ---------------------------------------------------------------------------
// Chinese enterprise market recognisers
//
// Every one of them is RE2 plus a boundary check, like the six above: the
// pattern finds a candidate, and a hand-written predicate decides whether the
// candidate is real. The predicates are what keep the false-positive rate low
// enough for the rules to be switched on in a customer environment.
// ---------------------------------------------------------------------------

// usccCharset is the GB 32100 alphabet: the digits plus the upper-case letters
// minus I, O, S, V and Z, which are excluded because they are easily confused
// with 1, 0, 5, U and 2.
const usccCharset = "0123456789ABCDEFGHJKLMNPQRTUWXY"

// usccWeights are the GB 32100 Mod 31-3 weights for the first 17 characters.
var usccWeights = [17]int{1, 3, 9, 27, 19, 26, 16, 17, 20, 29, 25, 13, 8, 24, 10, 30, 28}

var (
	// usccRe is the 18-character shape: registration department (1/5/9/Y),
	// institution category (1-9), six-digit region, nine-character subject code
	// and the check character. The Mod 31 checksum is verified below.
	usccRe = regexp.MustCompile(`[159Y][1-9][0-9]{6}[0-9A-HJ-NPQRTUWXY]{10}`)

	// jwtRe is the three-segment shape. The header and payload are decoded and
	// the signature is entropy-gated, because the shape alone matches prose.
	jwtRe = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]{16,}`)

	// dbConnURIRe and jdbcConnURIRe are the schemes that carry credentials in
	// the authority. The password is parsed out and checked against the
	// placeholder list below.
	dbConnURIRe   = regexp.MustCompile(`(?i)\b(?:mysql|postgres|postgresql|redis|rediss|mongodb|mongodb\+srv|amqp|amqps)://[^\s"'<>]+`)
	jdbcConnURIRe = regexp.MustCompile(`(?i)\bjdbc:(?:mysql|postgresql)://[^\s"'<>]+`)

	// internalIPv4Re is the RFC 1918 shape. Each octet is range-checked below.
	internalIPv4Re = regexp.MustCompile(`(?:10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}|172\.(?:1[6-9]|2[0-9]|3[01])\.[0-9]{1,3}\.[0-9]{1,3}|192\.168\.[0-9]{1,3}\.[0-9]{1,3})`)

	// cnPlateRe is the mainland plate shape: a province abbreviation, a
	// licensing letter (I and O are never issued), an optional separator, then
	// five or six characters.
	cnPlateRe = regexp.MustCompile(`[京津冀晋蒙辽吉黑沪苏浙皖闽赣鲁豫鄂湘粤桂琼渝川贵云藏陕甘青宁新][A-HJ-NP-Z](?:[·•][A-HJ-NP-Z0-9]{5,6}|[A-HJ-NP-Z0-9]{5,6})`)

	// The travel-document shapes. The eight-digit Taiwan permit is generic on
	// its own, which is why every candidate needs the context gate below.
	cnPassportRe   = regexp.MustCompile(`[EGDSP][0-9]{8}`)
	cnHomeReturnRe = regexp.MustCompile(`[HM][0-9]{8,10}`)
	cnTaiwanRe     = regexp.MustCompile(`[0-9]{8}`)
)

// usccByteSet is the GB 32100 alphabet as a byte table, used by the prefilter.
var usccByteSet = func() *[256]bool {
	var set [256]bool
	for i := 0; i < len(usccCharset); i++ {
		set[usccCharset[i]] = true
	}
	return &set
}()

// hasUSCCRun reports whether text holds at least 18 consecutive characters of
// the GB 32100 alphabet. A code cannot exist without such a run, so the check
// skips the regex on the overwhelming majority of requests for the price of one
// byte scan.
func hasUSCCRun(text string) bool {
	run := 0
	for i := 0; i < len(text); i++ {
		if usccByteSet[text[i]] {
			run++
			if run >= 18 {
				return true
			}
			continue
		}
		run = 0
	}
	return false
}

// detectUSCCCN finds unified social credit codes.
func detectUSCCCN(text string) []builtinSpan {
	if !hasUSCCRun(text) {
		return nil
	}
	var out []builtinSpan
	for _, m := range usccRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], asciiAlnum, asciiAlnum) {
			continue
		}
		if !validUSCC(text[m[0]:m[1]]) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// validUSCC verifies the GB 32100 check character. The shape already pins the
// department code and the institution category; the Mod 31 checksum is what
// separates a real code from an arbitrary 18-character string.
func validUSCC(s string) bool {
	if len(s) != 18 {
		return false
	}
	sum := 0
	for i := 0; i < 17; i++ {
		v := strings.IndexByte(usccCharset, s[i])
		if v < 0 {
			return false
		}
		sum += v * usccWeights[i]
	}
	c := 31 - sum%31
	if c == 31 {
		c = 0
	}
	return s[17] == usccCharset[c]
}

// detectJWTToken finds JSON Web Tokens.
func detectJWTToken(text string) []builtinSpan {
	var out []builtinSpan
	for _, m := range jwtRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], secretTokenBytes, secretTokenBytes) {
			continue
		}
		if !validJWT(text[m[0]:m[1]]) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// validJWT decodes the two JSON segments and entropy-gates the signature. A
// token whose header does not carry "alg" is not a JWT, and a signature of
// "aaaaaaaa..." is a placeholder.
func validJWT(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	header, ok := decodeJWTSegment(parts[0])
	if !ok {
		return false
	}
	var h struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(header, &h); err != nil || h.Alg == "" {
		return false
	}
	if _, ok := decodeJWTSegment(parts[1]); !ok {
		return false
	}
	return shannonEntropy(parts[2]) >= 3.5
}

// decodeJWTSegment base64url-decodes one segment and requires valid JSON.
func decodeJWTSegment(seg string) ([]byte, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil || !json.Valid(raw) {
		return nil, false
	}
	return raw, true
}

// detectDBConnURI finds connection strings that carry a real password.
func detectDBConnURI(text string) []builtinSpan {
	// Every pattern needs the scheme separator; without it there is nothing to
	// match, and the two case-insensitive alternations are the most expensive
	// recognisers in the pack.
	if !strings.Contains(text, "://") {
		return nil
	}
	var out []builtinSpan
	for _, re := range []*regexp.Regexp{dbConnURIRe, jdbcConnURIRe} {
		for _, m := range re.FindAllStringIndex(text, -1) {
			// "jdbc:mysql://..." matches both patterns: the scheme pattern sees
			// the "mysql://" half. Count the credential once, under the longer
			// match.
			if re == dbConnURIRe && m[0] >= len("jdbc:") &&
				strings.EqualFold(text[m[0]-len("jdbc:"):m[0]], "jdbc:") {
				continue
			}
			if !boundedBy(text, m[0], m[1], secretTokenBytes, secretTokenBytes) {
				continue
			}
			if !hasCredentialPassword(text[m[0]:m[1]]) {
				continue
			}
			out = append(out, builtinSpan{Start: m[0], End: m[1]})
		}
	}
	return out
}

// hasCredentialPassword reports whether the URI carries a real password in its
// authority. A connection string without userinfo is a configuration example,
// not a leaked credential.
func hasCredentialPassword(uri string) bool {
	i := strings.Index(uri, "://")
	if i < 0 {
		return false
	}
	rest := uri[i+3:]
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		if colon := strings.Index(authority[:at], ":"); colon >= 0 {
			return !isPlaceholderPassword(authority[colon+1 : at])
		}
	}
	// Java and Spring connection strings carry the credential as query
	// parameters instead of userinfo:
	// jdbc:mysql://host:3306/app?user=root&password=... has no "@" at all.
	return hasQueryPassword(rest)
}

// hasQueryPassword reports whether the query string carries a real password
// parameter. A placeholder value is not a credential, and neither is an empty
// one.
func hasQueryPassword(rest string) bool {
	q := strings.IndexByte(rest, '?')
	if q < 0 {
		return false
	}
	query := rest[q+1:]
	if h := strings.IndexByte(query, '#'); h >= 0 {
		query = query[:h]
	}
	for _, pair := range strings.Split(query, "&") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "password") {
			continue
		}
		if !isPlaceholderPassword(value) {
			return true
		}
	}
	return false
}

// placeholderPasswords are the values a template or a redacted document uses in
// place of a credential. Matching one of them would flag every sample config.
var placeholderPasswords = map[string]struct{}{
	"": {}, "<password>": {}, "<pass>": {}, "<pwd>": {}, "password": {}, "passwd": {},
	"pwd": {}, "changeme": {}, "change_me": {}, "example": {}, "your_password": {},
	"yourpassword": {}, "your-password": {}, "123456": {}, "12345678": {}, "secret": {},
	"xxx": {}, "xxxx": {}, "xxxxx": {}, "****": {}, "***": {}, "******": {},
}

// isPlaceholderPassword reports whether pw is a template value rather than a
// credential.
func isPlaceholderPassword(pw string) bool {
	pw = strings.Trim(strings.TrimSpace(pw), "<>{}[]\"'")
	if _, ok := placeholderPasswords[strings.ToLower(pw)]; ok {
		return true
	}
	// A value made of one repeated character is a redaction, not a password.
	return allSameByte(pw)
}

// detectInternalIP finds RFC 1918 addresses.
func detectInternalIP(text string) []builtinSpan {
	var out []builtinSpan
	for _, m := range internalIPv4Re.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], asciiDigits+".", asciiDigits+".") {
			continue
		}
		if !validIPv4Octets(text[m[0]:m[1]]) {
			continue
		}
		if hasVersionContext(text, m[0]) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// validIPv4Octets rejects a dotted quad whose octets are out of range.
func validIPv4Octets(ip string) bool {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}

// hasVersionContext rejects "v1.2.3.4" and "version 10.0.0.1": a dotted quad in
// a version string is a release number, not an address.
func hasVersionContext(text string, start int) bool {
	if start > 0 && (text[start-1] == 'v' || text[start-1] == 'V') {
		return true
	}
	lo := start - 16
	if lo < 0 {
		lo = 0
	}
	for lo < start && !utf8.RuneStart(text[lo]) {
		lo++
	}
	prefix := strings.ToLower(strings.TrimSpace(text[lo:start]))
	return strings.HasSuffix(prefix, "version") || strings.HasSuffix(prefix, "版本")
}

// cnProvinceSet is the 31 province abbreviations as a rune table.
var cnProvinceSet = func() *[65536]bool {
	var set [65536]bool
	for _, r := range "京津冀晋蒙辽吉黑沪苏浙皖闽赣鲁豫鄂湘粤桂琼渝川贵云藏陕甘青宁新" {
		set[r] = true
	}
	return &set
}()

// hasPlateCandidate reports whether text holds a province abbreviation followed
// by an ASCII letter. A plate cannot exist without that pair, so the check
// skips the regex on ordinary traffic for the price of one rune scan.
func hasPlateCandidate(text string) bool {
	prevProvince := false
	for _, r := range text {
		if prevProvince && r >= 'A' && r <= 'Z' {
			return true
		}
		prevProvince = r < 65536 && cnProvinceSet[r]
	}
	return false
}

// detectCNPlate finds mainland vehicle plates.
func detectCNPlate(text string) []builtinSpan {
	if !hasPlateCandidate(text) {
		return nil
	}
	var out []builtinSpan
	for _, m := range cnPlateRe.FindAllStringIndex(text, -1) {
		if !boundedBy(text, m[0], m[1], asciiAlnum, asciiAlnum) {
			continue
		}
		if !validCNPlateSuffix(text[m[0]:m[1]]) {
			continue
		}
		out = append(out, builtinSpan{Start: m[0], End: m[1]})
	}
	return out
}

// validCNPlateSuffix applies the new-energy rule: a six-character suffix is a
// green plate only when D or F sits first (small vehicle) or last (large
// vehicle). Five characters is an ordinary plate.
func validCNPlateSuffix(plate string) bool {
	runes := []rune(plate)
	i := 2 // province abbreviation + licensing letter
	if i < len(runes) && (runes[i] == '·' || runes[i] == '•') {
		i++
	}
	suffix := runes[i:]
	switch len(suffix) {
	case 5:
		return true
	case 6:
		return suffix[0] == 'D' || suffix[0] == 'F' || suffix[5] == 'D' || suffix[5] == 'F'
	}
	return false
}

// detectCNTravelID finds mainland passports, home-return permits and Taiwan
// permits. Every candidate needs a context word: the shapes are too generic to
// stand on their own.
func detectCNTravelID(text string) []builtinSpan {
	// The context gate is a hard requirement, so a text without any of the
	// words cannot produce a hit. One pass over the words is far cheaper than
	// three regexes over the whole body.
	if !containsAnyWord(text, travelIDContextWords) {
		return nil
	}
	var out []builtinSpan
	for _, re := range []*regexp.Regexp{cnPassportRe, cnHomeReturnRe, cnTaiwanRe} {
		for _, m := range re.FindAllStringIndex(text, -1) {
			if !boundedBy(text, m[0], m[1], asciiAlnum, asciiAlnum) {
				continue
			}
			if !hasTravelIDContext(text, m[0], m[1]) {
				continue
			}
			out = append(out, builtinSpan{Start: m[0], End: m[1]})
		}
	}
	return out
}

// containsAnyWord reports whether text contains at least one of words.
func containsAnyWord(text string, words []string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// travelIDContextWords are the words that turn a bare number into a travel
// document.
var travelIDContextWords = []string{"护照", "通行证", "回乡证", "台胞证", "证件号"}

// travelIDContextRunes is how far either side of the candidate the context word
// may sit.
const travelIDContextRunes = 20

// hasTravelIDContext reports whether a context word sits within
// travelIDContextRunes runes of the candidate.
func hasTravelIDContext(text string, start, end int) bool {
	window := text[runeWindowStart(text, start, travelIDContextRunes):runeWindowEnd(text, end, travelIDContextRunes)]
	for _, w := range travelIDContextWords {
		if strings.Contains(window, w) {
			return true
		}
	}
	return false
}

// runeWindowStart returns the byte offset runes runes before start, snapped to
// a rune boundary.
func runeWindowStart(text string, start, runes int) int {
	i := start
	for n := 0; n < runes && i > 0; n++ {
		i--
		for i > 0 && !utf8.RuneStart(text[i]) {
			i--
		}
	}
	return i
}

// runeWindowEnd returns the byte offset runes runes after end, snapped to a
// rune boundary.
func runeWindowEnd(text string, end, runes int) int {
	i := end
	for n := 0; n < runes && i < len(text); n++ {
		i++
		for i < len(text) && !utf8.RuneStart(text[i]) {
			i++
		}
	}
	return i
}
