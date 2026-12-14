/*
Copyright 2025 The HAMi Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Adapted for GPUWorks from Project-HAMi/HAMi v2.11.0
// de6be6a042a2fd1f4e46ad71cdf87270db3c382a, pkg/device/kunlun/vdevice.go.
// Only the input types and signatures were adapted; the bodies of trimMemory
// and FitVXPU are upstream's. No apiserver or kubelet is used.
package kunlunvxpu

const KunlunMaxMemory = 98304 // MiB

type usage struct {
	Health                  bool
	Used, Usedmem, Totalmem int64
}

type request struct{ Memreq int64 }

func trimMemory(m int64) int64 {
	temps := []int64{24576, 49152}
	for _, temp := range temps {
		if m <= temp {
			return temp
		}
	}
	return KunlunMaxMemory
}

func fitVXPU(device *usage, request request) bool {
	if !device.Health {
		return false
	}
	if request.Memreq+device.Usedmem > device.Totalmem {
		return false
	}
	if device.Used == 0 {
		return true
	}
	avgMem := device.Usedmem / device.Used
	return avgMem == request.Memreq
}
