package proto

// Android bundles are installed and verified on the device. An agent
// advertises only complete bundles and renews its registration on change.
const (
	AndroidRuntimeCap = "android.runtime.mobiinfer.0.5.6"
	CapAndroidNative  = "android.native"
	AndroidModelFile  = "qwen4-les-hexagon.gguf"
	AndroidEngine     = "mobiinfer"
	AndroidBundleCap  = "android.bundle."
	AndroidQ2K        = "qwen4-35b-a3b-q2k"
	AndroidQ40        = "qwen4-35b-a3b-q40"
)
