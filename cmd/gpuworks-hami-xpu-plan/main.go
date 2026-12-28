// gpuworks-hami-xpu-plan reports the native pool required for one P800 OAM.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"

	"gpuworks.ai/gpuworks/internal/accelerator/kunlunvxpu"
)

func main() {
	var requests []int64
	for _, arg := range os.Args[1:] {
		mib, err := strconv.ParseInt(arg, 10, 64)
		if err != nil {
			fmt.Fprintln(os.Stderr, "usage: gpuworks-hami-xpu-plan REQUEST_MiB [REQUEST_MiB ...]")
			os.Exit(2)
		}
		requests = append(requests, mib)
	}
	mib, slots, err := kunlunvxpu.Pool(requests)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]int64{"vf_count": int64(slots), "per_vf_mib": mib, "requested_instances": int64(len(requests))}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
