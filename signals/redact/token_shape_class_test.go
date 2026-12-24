package redact

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	classULID   = "ulid"
	classUUID   = "guid-uuid"
	classDashed = "uuid-dashless"
)

// classShape finds the lookalikes of one class in a case input and says what
// a value of the class is, so a fixture value that is not of the shape it
// claims fails here.
type classShape struct {
	find  *regexp.Regexp
	valid func(string) bool
}

// The checks below are written from the formats, not from the scanner, so a
// fixture value or a loosened check is caught.

const (
	crockfordUpper = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	hexDigits      = "0123456789abcdefABCDEF"
)

func onlyFrom(s, alphabet string) bool {
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune(alphabet, rune(s[i])) {
			return false
		}
	}
	return true
}

func isULID(s string) bool {
	return len(s) == 26 && s[0] >= '0' && s[0] <= '7' &&
		onlyFrom(strings.ToUpper(s), crockfordUpper)
}

func isHexOf(s string, sizes ...int) bool {
	return slices.Contains(sizes, len(s)) && onlyFrom(s, hexDigits)
}

func isUUID(s string) bool {
	parts := strings.Split(s, "-")
	if len(parts) != 5 {
		return false
	}
	for i, size := range []int{8, 4, 4, 4, 12} {
		if !isHexOf(parts[i], size) {
			return false
		}
	}
	return parts[2][0] >= '1' && parts[2][0] <= '8' &&
		strings.IndexByte("89abAB", parts[3][0]) >= 0
}

func classShapes() map[string]classShape {
	return map[string]classShape{
		classULID: {
			regexp.MustCompile(`\b[0-9A-Za-z]{26}\b`),
			isULID,
		},
		classUUID: {
			regexp.MustCompile(`[0-9A-Fa-f]{8}-[0-9A-Fa-f-]{27}`),
			isUUID,
		},
		classDashed: {
			regexp.MustCompile(`\b[0-9a-f]{16,32}\b`),
			func(s string) bool { return isHexOf(s, 16, 32) && s == strings.ToLower(s) },
		},
	}
}

func TestClassChecksRejectNearMisses(t *testing.T) {
	t.Parallel()
	const ulid = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	const uuid = "123e4567-e89b-42d3-a456-426614174000"
	shapes := classShapes()
	accept := map[string][]string{
		classULID: {ulid, strings.ToLower(ulid), "7ZZZZZZZZZZZZZZZZZZZZZZZZZ"},
		classUUID: {
			uuid,
			"123e4567-e89b-12d3-8456-426614174000",
			"123E4567-E89B-82D3-B456-426614174000",
		},
		classDashed: {strings.Repeat("a", 32), strings.Repeat("0", 16)},
	}
	reject := map[string][]string{
		classULID: {
			"8" + ulid[1:], ulid[:1] + "I" + ulid[2:], ulid[:1] + "L" + ulid[2:],
			ulid[:1] + "O" + ulid[2:], ulid[:1] + "U" + ulid[2:], ulid[:25], ulid + "A",
			ulid[:1] + "-" + ulid[2:], "",
		},
		classUUID: {
			"123e4567-e89b-02d3-a456-426614174000", "123e4567-e89b-92d3-a456-426614174000",
			"123e4567-e89b-42d3-c456-426614174000", "123e4567-e89b-42d3-0456-426614174000",
			"123e4567-e89b-42d3-a456-42661417400", "123e4567-e89b-42d3-a456-4266141740000",
			"123e4567e89b-42d3-a456-426614174000", "123e4567-e89b-42d3-a456-42661417400g",
		},
		classDashed: {
			strings.Repeat("a", 31), strings.Repeat("a", 33), strings.Repeat("a", 15),
			strings.Repeat("A", 32), strings.Repeat("g", 32),
		},
	}
	for class, values := range accept {
		for _, v := range values {
			if !shapes[class].valid(v) {
				t.Errorf("%s check rejects %q", class, v)
			}
		}
	}
	for class, values := range reject {
		for _, v := range values {
			if shapes[class].valid(v) {
				t.Errorf("%s check accepts the near miss %q", class, v)
			}
		}
	}
}

func TestDigestChecksRejectNearMisses(t *testing.T) {
	t.Parallel()
	for _, size := range []int{40, 64} {
		if !isHexOf(strings.Repeat("e", size), size) {
			t.Errorf("a hex digest of %d bytes is rejected", size)
		}
		for _, bad := range []string{strings.Repeat("e", size-1), strings.Repeat("e", size+1), strings.Repeat("z", size)} {
			if isHexOf(bad, size) {
				t.Errorf("%q is accepted as a digest of %d bytes", bad, size)
			}
		}
	}
}

func TestFixtureLookalikesHaveTheShapeOfTheirClass(t *testing.T) {
	t.Parallel()
	shapes := classShapes()
	checked := map[string]int{}
	cases := loadTokenShapes(t)
	for i := range cases {
		c := &cases[i]
		shape, ok := shapes[c.Class]
		if !ok {
			continue
		}
		for _, token := range shape.find.FindAllString(c.text(t), -1) {
			checked[c.Class]++
			if !shape.valid(token) {
				t.Errorf("%s: %q is not a %s", c.Name, token, c.Class)
			}
		}
	}
	for class := range shapes {
		if checked[class] == 0 {
			t.Errorf("no %s value was checked", class)
		}
	}
}

// Both spellings of a ULID have a case.
func TestFixtureHasUpperAndLowerCaseULIDs(t *testing.T) {
	t.Parallel()
	shape := classShapes()[classULID]
	var upper, lower bool
	cases := loadTokenShapes(t)
	for i := range cases {
		if cases[i].Class != classULID {
			continue
		}
		for _, token := range shape.find.FindAllString(cases[i].text(t), -1) {
			upper = upper || token == strings.ToUpper(token)
			lower = lower || token == strings.ToLower(token)
		}
	}
	if !upper || !lower {
		t.Errorf("ulid cases: upper case %v, lower case %v", upper, lower)
	}
}

func TestFixtureDigestsHaveTheirLength(t *testing.T) {
	t.Parallel()
	forms := map[string]*regexp.Regexp{
		"sha256":  regexp.MustCompile(`sha256[:=]([0-9a-f]*)`),
		"sha1":    regexp.MustCompile(`commit ([0-9a-f]*)`),
		"md5":     regexp.MustCompile(`md5 ([0-9a-f]*)`),
		"sha512-": regexp.MustCompile(`sha512-([A-Za-z0-9+/=]*)`),
	}
	want := map[string]int{"sha256": 64, "sha1": 40, "md5": 32, "sha512-": 88}
	seen := map[string]bool{}
	cases := loadTokenShapes(t)
	for i := range cases {
		c := &cases[i]
		if c.Class != "digest" {
			continue
		}
		for name, form := range forms {
			if m := form.FindStringSubmatch(c.text(t)); m != nil {
				seen[name] = true
				if len(m[1]) != want[name] {
					t.Errorf("%s: %s of %d bytes, want %d", c.Name, name, len(m[1]), want[name])
				}
			}
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("no %s digest was checked", name)
		}
	}
}
