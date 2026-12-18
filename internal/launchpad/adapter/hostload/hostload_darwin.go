//go:build darwin && cgo

package hostload

/*
#include <mach/mach.h>
#include <sys/sysctl.h>

static mach_port_t host(void) {
	static mach_port_t port = MACH_PORT_NULL;
	if (port == MACH_PORT_NULL) port = mach_host_self();
	return port;
}

static int cTicks(unsigned long long *busy, unsigned long long *total) {
	host_cpu_load_info_data_t info;
	mach_msg_type_number_t n = HOST_CPU_LOAD_INFO_COUNT;
	if (host_statistics(host(), HOST_CPU_LOAD_INFO, (host_info_t)&info, &n) != KERN_SUCCESS) return -1;
	*busy = (unsigned long long)info.cpu_ticks[CPU_STATE_USER] + info.cpu_ticks[CPU_STATE_SYSTEM] + info.cpu_ticks[CPU_STATE_NICE];
	*total = *busy + info.cpu_ticks[CPU_STATE_IDLE];
	return 0;
}

static int cMemory(unsigned long long *used, unsigned long long *total) {
	vm_statistics64_data_t vm;
	mach_msg_type_number_t n = HOST_VM_INFO64_COUNT;
	if (host_statistics64(host(), HOST_VM_INFO64, (host_info64_t)&vm, &n) != KERN_SUCCESS) return -1;
	vm_size_t page;
	if (host_page_size(host(), &page) != KERN_SUCCESS) return -1;
	unsigned long long mem = 0;
	size_t len = sizeof mem;
	if (sysctlbyname("hw.memsize", &mem, &len, NULL, 0) != 0) return -1;
	unsigned long long app = vm.internal_page_count > vm.purgeable_count ? vm.internal_page_count - vm.purgeable_count : 0;
	*used = (app + vm.wire_count + vm.compressor_page_count) * (unsigned long long)page;
	*total = mem;
	return 0;
}
*/
import "C"

import "errors"

// measurable is whether this build reads the host at all.
const measurable = true

func readTicks() (ticks, error) {
	var busy, total C.ulonglong
	if C.cTicks(&busy, &total) != 0 {
		return ticks{}, errors.New("hostload: host_statistics refused the CPU reading")
	}
	return ticks{busy: uint64(busy), total: uint64(total)}, nil
}

func readMemory() (used, total uint64, err error) {
	var u, t C.ulonglong
	if C.cMemory(&u, &t) != 0 {
		return 0, 0, errors.New("hostload: host_statistics64 refused the memory reading")
	}
	return uint64(u), uint64(t), nil
}
