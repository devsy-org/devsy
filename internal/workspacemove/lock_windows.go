//go:build windows

package workspacemove

func (j *Journal) Lock() (func(), error) {
	return func() {}, nil
}
