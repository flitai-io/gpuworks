package placement

import "testing"

func TestInspectLaunchFields(t *testing.T) {
	for _, test := range []struct {
		expression    string
		schemaField   string
		parallelField string
	}{
		{"node.runtime_driver", "runtime_driver", ""},
		{"node.tensor_parallel", "tensor_parallel", "tensor_parallel"},
		{"(node.runtime_driver, node.data_parallel)", "data_parallel", "data_parallel"},
		{`"gpu.tensor_parallel"`, "", ""},
	} {
		source := "def resolve(gpu):\n    node = gpu\n    return " + test.expression
		got := InspectLaunchFields(source)
		if got.Schema4Field() != test.schemaField || got.ParallelField != test.parallelField {
			t.Errorf("%s: got %+v", test.expression, got)
		}
	}
}
