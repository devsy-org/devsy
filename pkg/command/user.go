package command

import (
	"os/user"

	"github.com/devsy-org/devsy/internal/homedir"
)

func GetHome(userName string) (string, error) {
	if userName == "" {
		return homedir.UserHomeDir()
	}

	u, err := user.Lookup(userName)
	if err != nil {
		return "", err
	}

	return u.HomeDir, nil
}
