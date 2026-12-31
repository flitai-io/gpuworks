package runtime

import (
	"slices"
	"testing"
)

func TestImageCommandChanges(t *testing.T) {
	for config, want := range map[string][]string{
		`{"Entrypoint":["/e","a b"],"Cmd":["x"]}`: {"--change", `ENTRYPOINT ["/e","a b"]`, "--change", `CMD ["x"]`},
		`{"Entrypoint":["/e"],"Cmd":null}`:        {"--change", `ENTRYPOINT ["/e"]`, "--change", `CMD []`},
		`{"Entrypoint":null,"Cmd":["bash"]}`:      {"--change", `CMD ["bash"]`},
		`{}`:                                      {"--change", `CMD ["/bin/sh"]`},
	} {
		if got, err := ImageCommandChanges(config); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v; want %q", config, got, err, want)
		}
	}
	if _, err := ImageCommandChanges("oops"); err == nil {
		t.Error("no error for what is not a configuration")
	}
}
