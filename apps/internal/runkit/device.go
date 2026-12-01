package runkit

// Device is one accelerator visible to the job, as a backend found it.
// Index is the ordinal the tool sees (0-based, in the backend's order);
// Name and UUID are empty when the backend cannot tell.
type Device struct {
	Index int    `json:"index"`
	Name  string `json:"name,omitempty"`
	UUID  string `json:"uuid,omitempty"`
}
