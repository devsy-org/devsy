package spawnpolicy

import "testing"

const fieldArgOne = "runArgs[1]"

func limitCase(name string, ok bool, a ...string) checkCase {
	c := checkCase{name: name, s: args(a...)}
	if !ok {
		c.reason, c.field = ReasonResourceLimit, fieldArg0
	}
	return c
}

var limitCases = []checkCase{
	limitCase("pids ok", true, "--pids-limit=4096"),
	limitCase("pids one", true, "--pids-limit", "1"),
	limitCase("pids unlimited", false, "--pids-limit=-1"),
	limitCase("pids zero", false, "--pids-limit=0"),
	limitCase("pids too many", false, "--pids-limit=4097"),
	limitCase("pids text", false, "--pids-limit=max"),
	limitCase("pids hex read like Docker", true, "--pids-limit=0x10"),
	limitCase("pids octal read like Docker", true, "--pids-limit=010"),
	limitCase("pids invalid octal", false, "--pids-limit=08"),
	limitCase("pids hex too many", false, "--pids-limit=0x2000"),
	limitCase("pids empty", false, "--pids-limit="),
	limitCase("memory ok", true, "--memory=16g"),
	limitCase("memory short ok", true, "-m", "512m"),
	limitCase("memory attached ok", true, "-m2g"),
	limitCase("memory kib", true, "--memory=512KiB"),
	limitCase("memory decimal", true, "--memory=1.5g"),
	limitCase("memory spaced unit", true, "--memory=1 g"),
	limitCase("memory plain bytes", true, "--memory=1073741824"),
	limitCase("memory too big", false, "--memory=17g"),
	limitCase("memory terabyte", false, "--memory=1t"),
	limitCase("memory petabyte", false, "--memory=1PB"),
	limitCase("memory short too big", false, "-m", "999g"),
	limitCase("memory zero", false, "--memory=0"),
	limitCase("memory under one byte", false, "--memory=0.5b"),
	limitCase("memory kelvin sign", false, "--memory=1\u212aib"),
	limitCase("memory zero unit", false, "--memory=0g"),
	limitCase("memory negative", false, "--memory=-1"),
	limitCase("memory exponent", false, "--memory=1e12"),
	limitCase("memory text", false, "--memory=lots"),
	limitCase("memory double dot", false, "--memory=1.2.3g"),
	limitCase("memory padded", false, "--memory= 1g"),
	limitCase("swap ok", true, "--memory-swap=32g"),
	limitCase("swap unlimited", false, "--memory-swap=-1"),
	limitCase("swap too big", false, "--memory-swap=33g"),
	limitCase("reservation too big", false, "--memory-reservation=17g"),
	limitCase("reservation ok", true, "--memory-reservation=1g"),
	limitCase("shm ok", true, "--shm-size=4g"),
	limitCase("shm too big", false, "--shm-size=5g"),
	limitCase("shm huge split", false, "--shm-size", "100000g"),
	limitCase("shm zero", false, "--shm-size=0"),
	limitCase("cpus ok", true, "--cpus=16"),
	limitCase("cpus fraction", true, "--cpus", "0.5"),
	limitCase("cpus zero", false, "--cpus=0"),
	limitCase("cpus below one nano", false, "--cpus=1e-32"),
	limitCase("cpus one third", false, "--cpus=1/3"),
	limitCase("cpus underscore read as ten like Docker", true, "--cpus=1_0"),
	limitCase("cpus half as ratio", true, "--cpus=1/2"),
	limitCase("cpus huge exponent", false, "--cpus=1e999999999"),
	limitCase("cpus too many", false, "--cpus=17"),
	limitCase("cpus nan", false, "--cpus=NaN"),
	limitCase("cpus inf", false, "--cpus=Inf"),
	limitCase("cpus negative", false, "--cpus=-1"),
	{
		name:   "second flag over cap",
		s:      args("--memory=1g", "--memory=64g"),
		reason: ReasonResourceLimit,
		field:  fieldArgOne,
	},
}

func TestResourceLimits(t *testing.T) {
	t.Parallel()
	runCases(t, limitCases)
}
