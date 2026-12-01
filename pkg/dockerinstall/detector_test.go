package dockerinstall

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/suite"
)

type DetectorTestSuite struct {
	suite.Suite
	detector *Detector
}

func (s *DetectorTestSuite) SetupTest() {
	s.detector = NewDetector()
}

func TestDetectorSuite(t *testing.T) {
	suite.Run(t, new(DetectorTestSuite))
}

func (s *DetectorTestSuite) TestParseOSRelease_Ubuntu_WithCodename() {
	osRelease := `NAME="Ubuntu"
VERSION="22.04.1 LTS (Jammy Jellyfish)"
ID=ubuntu
ID_LIKE=debian
VERSION_ID="22.04"
VERSION_CODENAME=jammy`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal(DistroUbuntu, distro.ID)
	s.Equal("jammy", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_Ubuntu_WithoutCodename() {
	osRelease := `NAME="Ubuntu"
VERSION="22.04.1 LTS"
ID=ubuntu
ID_LIKE=debian
VERSION_ID="22.04"`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal(DistroUbuntu, distro.ID)
	s.Equal(
		ubuntuRelease2204,
		distro.Version,
		"Should fall back to VERSION_ID when codename missing",
	)
}

func (s *DetectorTestSuite) TestParseOSRelease_Debian_WithCodename() {
	osRelease := `NAME="Debian GNU/Linux"
VERSION="12 (bookworm)"
ID=debian
VERSION_ID="12"
VERSION_CODENAME=bookworm`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal(DistroDebian, distro.ID)
	s.Equal(CodenameBookworm, distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_Debian() {
	// Real-world example from Debian 13 (trixie)
	osRelease := `PRETTY_NAME="Debian GNU/Linux 13 (trixie)"
NAME="Debian GNU/Linux"
VERSION_ID="13"
VERSION="13 (trixie)"
VERSION_CODENAME=trixie
DEBIAN_VERSION_FULL=13.2
ID=debian
HOME_URL="https://www.debian.org/"
SUPPORT_URL="https://www.debian.org/support"
BUG_REPORT_URL="https://bugs.debian.org/"`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal(DistroDebian, distro.ID)
	s.Equal(CodenameTrixie, distro.Version, "Should extract VERSION_CODENAME, not VERSION_ID")
	s.False(isNumericVersion(distro.Version), "Version should be codename, not numeric")
}

func (s *DetectorTestSuite) TestParseOSRelease_Debian_WithoutCodename() {
	osRelease := `NAME="Debian GNU/Linux"
VERSION="12"
ID=debian
VERSION_ID="12"`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal(DistroDebian, distro.ID)
	s.Equal("12", distro.Version, "Should fall back to VERSION_ID")
}

func (s *DetectorTestSuite) TestParseOSRelease_Fedora() {
	osRelease := `NAME="Fedora Linux"
VERSION="39 (Workstation Edition)"
ID=fedora
VERSION_ID=39`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal("fedora", distro.ID)
	s.Equal("39", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_QuotedValues() {
	osRelease := `ID="ubuntu"
VERSION_CODENAME="jammy"`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal(DistroUbuntu, distro.ID)
	s.Equal("jammy", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_UnquotedValues() {
	osRelease := `ID=ubuntu
VERSION_CODENAME=jammy`

	distro := s.detector.parseOSRelease(strings.NewReader(osRelease))
	s.Equal(DistroUbuntu, distro.ID)
	s.Equal("jammy", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_Empty() {
	distro := s.detector.parseOSRelease(strings.NewReader(""))
	s.Equal("", distro.ID)
	s.Equal("", distro.Version)
}

func (s *DetectorTestSuite) TestMapDebianVersion() {
	tests := []struct {
		input    string
		expected string
	}{
		{"13\n", CodenameTrixie},
		{"12\n", CodenameBookworm},
		{"11\n", CodenameBullseye},
		{"10\n", CodenameBuster},
		{"9\n", CodenameStretch},
		{"8\n", CodenameJessie},
		{"12.5\n", CodenameBookworm},
		{"11/sid\n", CodenameBullseye},
		{"99\n", ""},
		{"invalid\n", ""},
	}

	for _, tt := range tests {
		result := s.detector.mapDebianVersion([]byte(tt.input))
		s.Equal(tt.expected, result, "Input: %s", tt.input)
	}
}

func (s *DetectorTestSuite) TestMapDebianID() {
	s.Equal(DistroRaspbian, s.detector.mapDebianID("osmc"))
	s.Equal(DistroDebian, s.detector.mapDebianID("linuxmint"))
	s.Equal(DistroDebian, s.detector.mapDebianID("unknown"))
}

func (s *DetectorTestSuite) TestIsNumericVersion() {
	tests := []struct {
		version  string
		expected bool
	}{
		{ubuntuRelease2204, true},
		{"11", true},
		{"12.5", true},
		{"jammy", false},
		{CodenameBookworm, false},
		{"focal", false},
		{"", false},
		{"1.2.3", true},
		{"v22.04", false},
		{"22-04", false},
	}

	for _, tt := range tests {
		result := isNumericVersion(tt.version)
		s.Equal(tt.expected, result, "Version: %s", tt.version)
	}
}

func (s *DetectorTestSuite) TestDetectOS() {
	os := s.detector.DetectOS()
	s.NotEmpty(os)
	s.Contains([]string{"linux", "darwin", "windows"}, os)
}

func (s *DetectorTestSuite) TestDistro_HasCodename() {
	tests := []struct {
		distro   *Distro
		expected bool
	}{
		{&Distro{ID: DistroUbuntu, Version: "jammy"}, true},
		{&Distro{ID: DistroDebian, Version: CodenameBookworm}, true},
		{&Distro{ID: DistroUbuntu, Version: ubuntuRelease2204}, false},
		{&Distro{ID: DistroDebian, Version: "12"}, false},
		{&Distro{ID: "fedora", Version: "39"}, false},
		{&Distro{ID: DistroUbuntu, Version: ""}, false},
	}

	for _, tt := range tests {
		result := tt.distro.HasCodename()
		s.Equal(tt.expected, result, "Distro: %s %s", tt.distro.ID, tt.distro.Version)
	}
}

func (s *DetectorTestSuite) TestParseOSRelease_CodenameBeforeVersionID() {
	input := "VERSION_CODENAME=jammy\nVERSION_ID=\"22.04\"\n"
	distro := s.detector.parseOSRelease(strings.NewReader(input))
	s.Equal("jammy", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_RequiresExactKeyPrefixes() {
	tests := []struct {
		name    string
		input   string
		id      string
		version string
	}{
		{"id_like alone", "ID_LIKE=debian\n", "", ""},
		{"id_like after id", "ID=ubuntu\nID_LIKE=debian\n", "ubuntu", ""},
		{"version_id_extra", "VERSION_ID_EXTRA=9\n", "", ""},
		{"version_codename_x", "VERSION_CODENAME_X=foo\n", "", ""},
		{"versionid", "VERSIONID=1\n", "", ""},
		{"xid", "XID=foo\n", "", ""},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			distro := s.detector.parseOSRelease(strings.NewReader(tt.input))
			s.Equal(tt.id, distro.ID)
			s.Equal(tt.version, distro.Version)
		})
	}
}

func (s *DetectorTestSuite) TestParseOSRelease_OnlyUnknownKeys() {
	input := "# comment\n\nNAME=\"Ubuntu\"\nID_LIKE=debian\nVERSION=\"22.04 LTS\"\n\n"
	distro := s.detector.parseOSRelease(strings.NewReader(input))
	s.Equal(&Distro{}, distro)
}

func (s *DetectorTestSuite) TestParseOSRelease_QuotesTrimmedPerKey() {
	parse := func(in string) *Distro {
		return s.detector.parseOSRelease(strings.NewReader(in))
	}
	s.Equal("ubuntu", parse("ID=\"ubuntu\"\n").ID)
	s.Equal("jammy", parse("VERSION_CODENAME=\"jammy\"\n").Version)
	s.Equal("22.04", parse("VERSION_ID=\"22.04\"\n").Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_SingleQuotesKept() {
	input := "ID='ubuntu'\nVERSION_ID='22.04'\n"
	distro := s.detector.parseOSRelease(strings.NewReader(input))
	s.Equal("'ubuntu'", distro.ID)
	s.Equal("'22.04'", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_OverlongLineReturnsEmpty() {
	input := "ID=ubuntu\n" + strings.Repeat("a", 70000) + "\n"
	distro := s.detector.parseOSRelease(strings.NewReader(input))
	s.Equal("", distro.ID)
	s.Equal("", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_ReaderErrorReturnsEmpty() {
	r := io.MultiReader(strings.NewReader("ID=ubuntu\n"), iotest.ErrReader(errors.New("boom")))
	distro := s.detector.parseOSRelease(r)
	s.Equal(&Distro{}, distro)
}

func (s *DetectorTestSuite) TestParseOSRelease_LastLineWithoutNewline() {
	distro := s.detector.parseOSRelease(strings.NewReader("ID=debian\nVERSION_CODENAME=bookworm"))
	s.Equal("debian", distro.ID)
	s.Equal("bookworm", distro.Version)
}

func (s *DetectorTestSuite) TestParseOSRelease_CRLFLineEndings() {
	distro := s.detector.parseOSRelease(strings.NewReader("ID=ubuntu\r\nVERSION_ID=\"22.04\"\r\n"))
	s.Equal("ubuntu", distro.ID)
	s.Equal("22.04", distro.Version)
}
