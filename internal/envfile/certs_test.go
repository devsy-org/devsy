package envfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuilderCertDir(t *testing.T) {
	const imageCertDir = "/image/certs"
	tests := []struct {
		name      string
		value     string
		certs     string
		env       map[string]string
		wantValue string
		wantSet   bool
	}{
		{name: "dropped when the image has certificates", value: builderCertDir, certs: "ca"},
		{name: "dropped for the previous builder", value: previousBuilderCertDir, certs: "ca"},
		{
			name: "kept when the image has none", value: builderCertDir,
			wantValue: builderCertDir, wantSet: true,
		},
		{
			name: "keeps a configured directory", value: imageCertDir, certs: "ca",
			wantValue: imageCertDir, wantSet: true,
		},
		{
			name: "replaced by the image's", value: builderCertDir, certs: "ca",
			env:       map[string]string{certDirEnvVar: imageCertDir},
			wantValue: imageCertDir, wantSet: true,
		},
	}
	for _, tt := range tests {
		for name, apply := range map[string]func(string){
			"Apply": func(path string) {
				raw, err := json.Marshal(EnvFile{Env: tt.env})
				require.NoError(t, err)
				writeFile(t, path, string(raw))
				Apply()
			},
			"MergeAndApply": func(string) { MergeAndApply(tt.env) },
		} {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				path := useTempLocation(t)
				bundle := filepath.Join(t.TempDir(), "ca.crt")
				writeFile(t, bundle, tt.certs)
				original := systemCertFiles
				systemCertFiles = []string{filepath.Join(t.TempDir(), "missing"), bundle}
				t.Cleanup(func() { systemCertFiles = original })
				t.Setenv(certDirEnvVar, tt.value)

				apply(path)

				value, set := os.LookupEnv(certDirEnvVar)
				require.Equal(t, tt.wantSet, set)
				require.Equal(t, tt.wantValue, value)
			})
		}
	}
}
