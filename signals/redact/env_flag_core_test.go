package redact

import "testing"

// These are the inputs of the Core environment redactor test table, with the
// output Core gives for each. R2 gives the same output for all of them except
// a 3 byte credential value, which R2 does not register (minimum 4) and Core
// does; that difference is not about flags.
func TestEnvironmentFlagsMatchTheCoreRedactor(t *testing.T) {
	t.Parallel()
	m := defaultMask
	tests := []struct {
		name string
		env  []string
		text string
		want string
	}{
		{"lower", []string{"TOKEN=true"}, "a true b", "a true b"},
		{"upper case", []string{"TOKEN=TRUE"}, "a TRUE true b", "a TRUE true b"},
		{"mixed off", []string{"PASSWORD=Off"}, "a off Off b", "a off Off b"},
		{"digit", []string{"SECRET=1"}, "a 1 b", "a 1 b"},
		{"empty value", []string{"TOKEN="}, "a  b x", "a  b x"},
		{"leading space", []string{"TOKEN= true"}, "a  true b", "a " + m + " b"},
		{"trueish", []string{"TOKEN=trueish"}, "a trueish b", "a " + m + " b"},
		{"suffix", []string{"TOKEN=true;x"}, "a true;x b true", "a " + m + " b true"},
		{"real", []string{"TOKEN=realsecret-value-1"}, "a realsecret-value-1 b", "a " + m + " b"},
		{"two names", []string{"TOKEN=yes", "API_KEY=No"}, "a yes No b", "a yes No b"},
		{"auth names", []string{"GITHUB_AUTH=true", "AUTH_ENABLED=1"}, "a true 1 b", "a true 1 b"},
		{
			"other name",
			[]string{"PORT=8081", "NAME=abcdefgh"},
			"a 8081 abcdefgh b",
			"a 8081 abcdefgh b",
		},
		{"word value", []string{"TOKEN=enabled"}, "a enabled b", "a " + m + " b"},
		{"three bytes, Core masks", []string{"TOKEN=abc"}, "a abc b", "a abc b"},
	}
	for _, test := range tests {
		if got := New(Options{Environment: test.env}).Redact(test.text); got != test.want {
			t.Errorf("%s: Redact(%q) = %q, want %q", test.name, test.text, got, test.want)
		}
	}
}
