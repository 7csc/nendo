//go:build linux

package usecase

import (
	"syscall"

	"github.com/opencontainers/runc/libcontainer/configs"
	"github.com/opencontainers/runc/libcontainer/devices"
)

const containerMemoryLimit = 512 * 1024 * 1024

var defaultCapabilities = []string{
	"CAP_CHOWN",
	"CAP_DAC_OVERRIDE",
	"CAP_FOWNER",
	"CAP_MKNOD",
	"CAP_NET_RAW",
	"CAP_SETGID",
	"CAP_SETUID",
	"CAP_SETFCAP",
	"CAP_SETPCAP",
	"CAP_NET_BIND_SERVICE",
	"CAP_SYS_CHROOT",
	"CAP_KILL",
	"CAP_AUDIT_WRITE",
}

// charDevice describes a character device node created in the container's /dev.
func charDevice(path string, major, minor int64) *devices.Device {
	return &devices.Device{
		Rule: devices.Rule{
			Type:        devices.CharDevice,
			Major:       major,
			Minor:       minor,
			Permissions: "rwm",
			Allow:       true,
		},
		Path:     path,
		FileMode: 0666,
		Uid:      0,
		Gid:      0,
	}
}

// ToDo: Fix deprecated usage of library
func generateConfig(id, rootfs string) *configs.Config {
	defaultMountFlags := syscall.MS_NOEXEC | syscall.MS_NOSUID

	allowedDevices := []*devices.Rule{
		{
			Type:        'a',
			Major:       -1,
			Minor:       -1,
			Permissions: "rwm",
			Allow:       true,
		},
	}

	return &configs.Config{
		Rootfs: rootfs,
		Capabilities: &configs.Capabilities{
			Bounding: defaultCapabilities,
		},
		Namespaces: configs.Namespaces([]configs.Namespace{
			{Type: configs.NEWNS},
			{Type: configs.NEWPID},
			{Type: configs.NEWIPC},
			{Type: configs.NEWUTS},
			// {Type: configs.NEWNET},
			// {Type: configs.NEWCGROUP},
		}),
		Cgroups: &configs.Cgroup{
			Name:   id,
			Parent: "system",
			Resources: &configs.Resources{
				Memory:  containerMemoryLimit,
				Devices: allowedDevices,
			},
		},
		Mounts: []*configs.Mount{
			{Source: "proc", Destination: "/proc", Device: "proc", Flags: defaultMountFlags},
			{Source: "sysfs", Destination: "/sys", Device: "sysfs", Flags: defaultMountFlags},
			{Source: "tmpfs", Destination: "/dev", Device: "tmpfs", Flags: defaultMountFlags},
		},
		Devices: []*devices.Device{
			charDevice("/dev/null", 1, 3),
			charDevice("/dev/zero", 1, 5),
			charDevice("/dev/full", 1, 7),
			charDevice("/dev/tty", 5, 0),
			charDevice("/dev/random", 1, 8),
			charDevice("/dev/urandom", 1, 9),
		},
		Hostname: id,
	}
}
