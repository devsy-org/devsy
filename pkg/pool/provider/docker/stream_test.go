package docker

func (s *ProviderSuite) TestStreamTailHandlesExactFillWrapAndLargeWrites() {
	out := tailBuffer{limit: 5}
	for _, step := range []struct {
		write, tail string
		truncated   bool
	}{
		{"ab", "ab", false},
		{"cde", "abcde", false},
		{"fg", "cdefg", true},
		{"hijk", "ghijk", true},
		{"lmnopqr", "nopqr", true},
		{"st", "pqrst", true},
	} {
		n, err := out.Write([]byte(step.write))
		s.Require().NoError(err)
		s.Equal(len(step.write), n)
		s.Equal(step.tail, string(out.bytes()))
		s.Equal(step.truncated, out.truncated)
	}
}
