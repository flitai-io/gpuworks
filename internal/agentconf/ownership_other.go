//go:build !unix

package agentconf

func preserveOwner(dst, tmp string) {}
