package workspacemove

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSettleBindsKeepsFilesThatTravelWithAFolder(t *testing.T) {
	mount := func(source string) MountPlan {
		return MountPlan{Type: "bind", Source: source}
	}
	journal := &Journal{
		Binds: []BindPlan{{Source: "/p/conf"}, {Source: "/p"}},
		Containers: []ContainerPlan{
			{Name: "db", Mounts: []MountPlan{mount("/p/init.sql"), mount("/etc/hosts")}},
		},
	}
	builder := &planBuilder{
		journal: journal,
		opts:    PlanOptions{Extra: []BindPlan{{Source: "/p"}}},
		files:   []string{"/p/init.sql", "/etc/hosts"},
	}

	builder.settleBinds()

	assert.Equal(t, []BindPlan{{Source: "/p"}}, journal.Binds)
	assert.Equal(t, []MountPlan{mount("/p/init.sql")}, journal.Containers[0].Mounts)
	assert.Len(t, journal.NotMoved, 1)
}
