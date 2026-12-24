package redact

import (
	"io"
	"log/slog"
	"testing"
)

func TestSlogKnownOverRedactions(t *testing.T) {
	t.Parallel()
	const (
		htmlKey = "a<"
		items   = "items"
		outer   = "outer"
		room    = "my room"
		leaf    = "leaf"
	)
	factories := slogHandlerFactories()
	for _, tc := range []struct {
		name, registry string
		factory        slogHandlerFactory
		input, want    slog.Attr
	}{
		// Known over-redaction: the guard renames a key based on its HTML-escaped form.
		{
			"JSON key", `a\u003c`, factories[jsonFormat],
			slog.String(htmlKey, "ordinary"), slog.String(defaultMask, "ordinary"),
		},
		// Known over-redaction: Text masks a list based on its JSON form.
		{"Text list", `["pear"]`, factories["text"], slog.Any(items, []string{"pear"}), slog.String(items, defaultMask)},
		// Known over-redaction: Text omits a safe child under a whitespace group.
		{
			"Text group prefix", `"outer.my room"`, factories["text"],
			slog.Group(outer, slog.Group(room, slog.String(leaf, "ordinary"))),
			slog.Attr{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const message = "ordinary record"
			input := slogSinkInput{attr: tc.input, message: message}
			stock := slogSinkField(t, tc.factory, false, input)
			r := New(Options{Values: []string{tc.registry}})
			wrapped := func(w io.Writer, opts *slog.HandlerOptions) slog.Handler {
				return NewHandler(tc.factory(w, opts), r)
			}
			got := slogSinkField(t, wrapped, false, input)
			want := slogSinkField(
				t,
				tc.factory,
				false,
				slogSinkInput{attr: tc.want, message: message},
			)
			if r.ContainsValue(stock) || stock == want {
				t.Fatalf("invalid stock control: %q", stock)
			}
			if got != want {
				t.Errorf("got %q, want known over-redaction %q", got, want)
			}
		})
	}
}
