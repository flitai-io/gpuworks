package inferenceapi

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func TestSpeechExampleValuesStayOutOfActualRequests(t *testing.T) {
	op := Operation{
		Type: OperationAudioSpeech,
		Inputs: []InputField{
			{Name: "voice", Kind: "select"},
			{Name: "ref_audio", Kind: "audio", Encoding: "data_url"},
		},
		ExampleInput: map[string]string{"voice": "casual_female", "ref_audio": "@reference.wav"},
	}
	example, err := BuildExample(op, "speech")
	if err != nil {
		t.Fatal(err)
	}
	for name, snippet := range map[string]string{"curl": example.Curl, "python": example.Python} {
		if !strings.Contains(snippet, "reference.wav") || !strings.Contains(snippet, "base64.b64encode(audio.read())") ||
			!strings.Contains(snippet, "data:audio/wav;base64,") || !strings.Contains(snippet, "casual_female") {
			t.Errorf("%s does not encode the reference file or include the example voice:\n%s", name, snippet)
		}
	}

	actual, err := ComposeRequest(op, "speech", map[string]any{"input": "Hello"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(actual, &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 2 || body["input"] != "Hello" || body["model"] != "speech" {
		t.Fatalf("example fields leaked into request: %s", actual)
	}
}

func TestSpeechExampleRejectsInvalidDeclaredValues(t *testing.T) {
	for field, value := range map[string]string{"voice": "unknown", "ref_audio": "@/tmp/reference.wav", "speaker": "female"} {
		op := Operation{
			Type: OperationAudioSpeech,
			Inputs: []InputField{
				{Name: "voice", Kind: "select", Options: []string{"casual_female"}},
				{Name: "ref_audio", Kind: "audio", Encoding: "data_url"},
			},
			ExampleInput: map[string]string{field: value},
		}
		if _, err := BuildExample(op, "speech"); err == nil || !strings.Contains(err.Error(), "example_input."+field) {
			t.Errorf("example_input.%s = %q, want validation error, got %v", field, value, err)
		}
	}
}

func TestNormalizeSpeechExampleRejectsMultipleReferenceAudio(t *testing.T) {
	_, err := NormalizeContract(Contract{Operations: []Operation{{
		Type:         OperationAudioSpeech,
		Inputs:       []InputField{{Name: "ref_audio", Kind: "audio", Encoding: "data_url", Multiple: true}},
		ExampleInput: map[string]string{"ref_audio": "@reference.wav"},
	}}})
	if err == nil || !strings.Contains(err.Error(), "example_input.ref_audio: must name a single-valued input") {
		t.Fatalf("expected a field-specific catalog validation error, got %v", err)
	}
}

func TestSpeechExampleProvidesDecodableReferenceForBaseModel(t *testing.T) {
	op := Operation{
		Type:            OperationAudioSpeech,
		RequestDefaults: map[string]any{"task_type": "Base", "response_format": "wav"},
		Inputs: []InputField{
			{Name: "ref_audio", Kind: "audio", Encoding: "data_url", Required: true},
			{Name: "ref_text", Kind: "text", Required: true},
		},
	}
	example, err := BuildExample(op, "served")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Audio string `json:"ref_audio"`
		Text  string `json:"ref_text"`
		Voice string `json:"voice"`
	}
	if err := json.Unmarshal(example.Request.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Text == "" || body.Voice != "" {
		t.Fatal("speech example must preserve the transcript and avoid an undeclared voice")
	}
	payload, ok := strings.CutPrefix(body.Audio, "data:audio/wav;base64,")
	if !ok {
		t.Fatal("missing WAV data URL")
	}
	wav, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(wav) < 44 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" || string(wav[36:40]) != "data" {
		t.Fatal("reference audio must be a WAV file, not a placeholder byte")
	}
	byteRate := binary.LittleEndian.Uint32(wav[28:32])
	size := binary.LittleEndian.Uint32(wav[40:44])
	if byteRate == 0 || int(size) != len(wav)-44 || size < byteRate {
		t.Fatalf("speech backend requires at least one second of reference audio: %d bytes at %d B/s", size, byteRate)
	}
	for _, snippet := range []string{example.Curl, example.Python} {
		if !strings.Contains(snippet, body.Audio) || !strings.Contains(snippet, placeholderWAVComment) {
			t.Fatal("both runnable examples must include the reference and explain how to replace it")
		}
	}
}

func TestSpeechExampleOnlyFillsMissingRequiredAudio(t *testing.T) {
	field := InputField{Name: "ref_audio", Kind: "audio", Encoding: "data_url"}
	op := Operation{Type: OperationAudioSpeech, Inputs: []InputField{field}}
	if _, exists := exampleInputs(op)[field.Name]; exists {
		t.Fatal("optional references must not switch preset voices to cloning")
	}
	op.Inputs[0].Required = true
	op.ExampleInput = map[string]string{field.Name: "@reference.wav"}
	if got := exampleInputs(op)[field.Name]; got != "@reference.wav" {
		t.Fatal("an explicit reference file must win over the generated audio")
	}
}
