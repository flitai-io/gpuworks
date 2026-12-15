variable "PICOLAUNCH_SRC" {
  description = "Directory containing the original spark-max picolaunch Go module"
  default = ""
  validation {
    condition = PICOLAUNCH_SRC != ""
    error_message = "Set PICOLAUNCH_SRC to the spark-max-c870ce4-r1 picolaunch source directory."
  }
}

group "default" {
  targets = ["text", "vision"]
}

target "text" {
  context = "."
  contexts = { pico-src = PICOLAUNCH_SRC }
  dockerfile = "Dockerfile"
  platforms = ["linux/arm64"]
  tags = ["gpuworks/pico-dgx-ds4:spark-max-c870ce4-r2"]
}

target "vision" {
  context = "."
  dockerfile = "Dockerfile.vision"
  platforms = ["linux/arm64"]
  contexts = { pico-runtime = "target:text" }
  args = { PICO_IMAGE = "pico-runtime" }
  tags = ["gpuworks/pico-dgx-ds4:spark-max-c870ce4-vision-r1"]
}
