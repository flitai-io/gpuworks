package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// A database without the row, or with a corrupt one, is the default branding;
// a written branding reads back unchanged and stores only the fields set.
func TestBrandingDefaultsAndRoundTrip(t *testing.T) {
	st, err := Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if got := st.Branding(); got != (Branding{}) {
		t.Fatalf("fresh branding = %+v, want zero", got)
	}
	want := Branding{ProductName: "Acme AI", Logo: "data:image/png;base64,AA=="}
	if err := st.SetBranding(want); err != nil {
		t.Fatal(err)
	}
	if raw := st.GetSetting(SettingBranding); raw != `{"product_name":"Acme AI","logo":"data:image/png;base64,AA=="}` {
		t.Fatalf("stored value = %s", raw)
	}
	if got := st.Branding(); got != want {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
	want.ThemeColor = "cinnabar"
	if err := st.SetBranding(want); err != nil {
		t.Fatal(err)
	}
	if raw := st.GetSetting(SettingBranding); raw != `{"product_name":"Acme AI","logo":"data:image/png;base64,AA==","theme_color":"cinnabar"}` {
		t.Fatalf("stored branding with colour = %s", raw)
	}
	if got, err := st.ReadBranding(t.Context()); err != nil || got != want {
		t.Fatalf("branding with colour = %+v, %v, want %+v", got, err, want)
	}
	want.ThemeMode = "system"
	if err := st.SetBranding(want); err != nil {
		t.Fatal(err)
	}
	if raw := st.GetSetting(SettingBranding); raw != `{"product_name":"Acme AI","logo":"data:image/png;base64,AA==","theme_color":"cinnabar","theme_mode":"system"}` {
		t.Fatalf("stored branding with mode = %s", raw)
	}
	if got, err := st.ReadBranding(t.Context()); err != nil || got != want {
		t.Fatalf("branding with mode = %+v, %v, want %+v", got, err, want)
	}
	if err := st.SetBranding(Branding{LogoDark: "data:image/png;base64,Ag=="}); !errors.Is(err, ErrDarkLogoRequiresLogo) || st.Branding() != want {
		t.Fatal("cannot replace an existing branding with a dark logo only")
	}
	want.LogoDark = "data:image/png;base64,Ag=="
	if err := st.SetBranding(want); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ReadBranding(t.Context()); err != nil || got != want {
		t.Fatal("expected both logos after read")
	}
	if err := st.SetSetting(SettingBranding, `{"product_name":`); err != nil {
		t.Fatal(err)
	}
	if got := st.Branding(); got != (Branding{}) {
		t.Fatalf("corrupt value = %+v, want zero", got)
	}
}
