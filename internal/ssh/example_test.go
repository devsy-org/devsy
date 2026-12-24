package ssh_test

import (
	"io"
	"os"

	"github.com/devsy-org/devsy/internal/ssh"
)

func ExampleListenAndServe() {
	_ = ssh.ListenAndServe(":2222", func(s ssh.Session) {
		_, _ = io.WriteString(s, "Hello world\n")
	})
}

func ExamplePasswordAuth() {
	_ = ssh.ListenAndServe(":2222", nil,
		ssh.PasswordAuth(func(_ ssh.Context, pass string) bool {
			return pass == "secret"
		}),
	)
}

func ExampleNoPty() {
	_ = ssh.ListenAndServe(":2222", nil, ssh.NoPty())
}

func ExamplePublicKeyAuth() {
	_ = ssh.ListenAndServe(":2222", nil,
		ssh.PublicKeyAuth(func(_ ssh.Context, key ssh.PublicKey) bool {
			data, _ := os.ReadFile("/path/to/allowed/key.pub")
			allowed, _, _, _, _ := ssh.ParseAuthorizedKey(data)
			return ssh.KeysEqual(key, allowed)
		}),
	)
}

func ExampleHostKeyFile() {
	_ = ssh.ListenAndServe(":2222", nil, ssh.HostKeyFile("/path/to/host/key"))
}
