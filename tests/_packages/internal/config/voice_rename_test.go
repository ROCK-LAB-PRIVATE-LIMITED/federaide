package config

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestVoiceSettingsReadPreviousGatewayName(t *testing.T) {
	var global GlobalSettings
	data := fmt.Appendf(nil, `{"%[1]s_enabled":true,"%[1]s_account":"owner","%[1]s_server":"https://saved.example",
		"voxfederaide_account":"new-owner","voice_stt_provider":"%[1]s"}`, LegacyVoiceProvider)
	if err := json.Unmarshal(data, &global); err != nil {
		t.Fatal(err)
	}
	if !global.VoxFederaideEnabled || global.VoxFederaideServer != "https://saved.example" ||
		global.VoxFederaideAccount != "new-owner" || global.VoiceSTTProvider != "voxfederaide" {
		t.Fatal("global settings did not preserve the saved connection and provider")
	}

	var agent AgentConfig
	data = fmt.Appendf(nil, `{"%[1]s":"rita","voice_provider":"%[1]s",
		"voice_tts_routes":{"%[1]s":{"endpoint":"https://agent.example"}}}`, LegacyVoiceProvider)
	if err := json.Unmarshal(data, &agent); err != nil {
		t.Fatal(err)
	}
	if agent.VoxFederaide != "rita" || agent.VoiceProvider != "voxfederaide" ||
		agent.VoiceTTSRoutes["voxfederaide"].Endpoint != "https://agent.example" {
		t.Fatal("agent settings did not preserve the saved voice and route")
	}
}
