package apps

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The codes appindex and apprepo raise are the ones package messages names
// for the console (which translates messages' codes): the same strings.
func TestIndexCodesAreTheConsolesCodes(t *testing.T) {
	for got, want := range map[string]string{
		appindex.CodeInvalid:            messages.ErrorAppIndexInvalid,
		appindex.CodeFormat:             messages.ErrorAppIndexFormat,
		appindex.CodeAppName:            messages.ErrorAppIndexAppName,
		appindex.CodeAppDuplicate:       messages.ErrorAppIndexAppDuplicate,
		appindex.CodeAppOrder:           messages.ErrorAppIndexAppOrder,
		appindex.CodeVersionInvalid:     messages.ErrorAppIndexVersionInvalid,
		appindex.CodeVersionDuplicate:   messages.ErrorAppIndexVersionDuplicate,
		appindex.CodeVersionOrder:       messages.ErrorAppIndexVersionOrder,
		appindex.CodePath:               messages.ErrorAppIndexPath,
		appindex.CodeChecksum:           messages.ErrorAppIndexChecksum,
		appindex.CodeFileMissing:        messages.ErrorAppIndexFileMissing,
		appindex.CodeComposeInvalid:     messages.ErrorAppIndexComposeInvalid,
		appindex.CodeComposeMismatch:    messages.ErrorAppIndexComposeMismatch,
		appindex.CodeSchemaUnsupported:  messages.ErrorAppIndexSchemaUnsupported,
		appindex.CodeLimit:              messages.ErrorAppIndexLimit,
		appindex.CodeBundle:             messages.ErrorAppIndexBundle,
		appindex.CodeNeedsNewerPlatform: messages.ErrorAppNeedsNewerPlatform,
		apprepo.CodeUnreachable:         messages.ErrorAppRepositoryUnreachable,
		apprepo.CodeNotCached:           messages.ErrorAppRepositoryNotCached,
	} {
		if got != want {
			t.Errorf("%s is not %s", got, want)
		}
	}
}
