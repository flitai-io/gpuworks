// Package kunlunvxpu applies HAMi's P800 OAM admission rules to a native VF pool.
package kunlunvxpu

import "fmt"

// Pool sizes requests in MiB on one physical function. Each provisioned VF
// reserves its full slice even when it has no serving process.
func Pool(requests []int64) (shareMiB int64, slots int, err error) {
	device := usage{Health: true, Totalmem: KunlunMaxMemory}
	for _, mib := range requests {
		if mib <= 0 || mib > KunlunMaxMemory/2 {
			return 0, 0, fmt.Errorf("requested %d MiB exceeds the VF range 1..49152", mib)
		}
		shareMiB = trimMemory(mib)
		if !fitVXPU(&device, request{Memreq: shareMiB}) {
			return 0, 0, fmt.Errorf("HAMi cannot place a %d MiB slice after %d slices totalling %d MiB on this P800", shareMiB, device.Used, device.Usedmem)
		}
		device.Used++
		device.Usedmem += shareMiB
	}
	if device.Used == 0 {
		return 0, 0, fmt.Errorf("supply at least one instance memory request in MiB")
	}
	return shareMiB, int(KunlunMaxMemory / shareMiB), nil
}
