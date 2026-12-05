package app

import (
	"testing"
	"time"
)

func TestInferenceTimeoutIsIndependentOfDirectoryClient(t *testing.T) {
	host := NewHost("/unused", "token")
	inference := host.InferenceClient()
	if inference == host.Client || inference.Timeout < time.Minute {
		t.Fatal("inference inherits short directory deadline")
	}
	if host.Client.Timeout != 30*time.Second {
		t.Fatal("directory deadline changed")
	}
	host.Client.Timeout = time.Millisecond
	if inference.Timeout < time.Minute {
		t.Fatal("directory change shortened inference")
	}
}
