package openrouter

import (
	"context"

	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

// RevoiceModels are the models a revoicing speaks with, the first that voices
// every chunk winning: Fish Audio S3 Pro, free while OpenRouter lists it so,
// then S2.1 Pro. Both took several speakers in one request and answered PCM
// at 44.1 kHz, measured on 2026-12-03; S3 Pro was chosen by ear over Gemini
// 3.8 Flash, which sounds like the NotebookLM a revoicing replaces.
var RevoiceModels = []string{"fish-audio/s3-pro:free", "fish-audio/s2.1-pro"}

// RevoicePool is the stock voices a revoicing casts from: Fish Audio's
// English, middle-aged official voices plus a few licensed female ones to
// even the registers (voice library, source official+licensed, tag
// middle-aged; picked 2026-12-08). Not yet each heard on S3 Pro.
var RevoicePool = speakapp.VoicePool{
	Female: []string{
		"4ec0561c8ccb4580927973107c7f8c73", // Aubrey (licensed)
		"6611aa6363d845eab454c442ee75f5af", // Calm Reflective Voice (licensed)
		"ee343f17393e48fbb79e634bc0c131e6", // Diana
		"9a9cf47702da476aa4629e2506d4a857", // Hannah
		"e3cd384158934cc9a01029cd7d278634", // Laura
		"57bdc0132f1d4e658a3e0f418d4d939d", // Luminous Expressive Female (licensed)
		"22220edad3e748d386b68377ae0fe0f2", // Margaret
		"b347db033a6549378b48d00acb0d06cd", // Selene
		"d96e903b57be4742b105dfb0d3e26d51", // SHILPA (licensed)
		"14e37eff00a843ed9a9daa5ece7988da", // Sofiah (licensed)
		"67a870d2cdc347878f363224d2abaf9c", // Wenona the Host (licensed)
	},
	Male: []string{
		"bf322df2096a46f18c579d0baa36f41d", // Adrian
		"8d5d5e17e2fa4b6cb587ece7198be0d9", // Alastair
		"c913e2f3869449568fc3fc08dfa21dfe", // Andries
		"92043c137df543c2af5f83bdbed2f27b", // Bobby
		"78b52c289ec74aa0b16edfe36c92413c", // Brian
		"274434b3256f4e4cb35f8fc9fd54c1b8", // Caleb
		"3fdb457debb744ca9cfe9e2ce99a2deb", // Cathal
		"5ce84bbd213b4943bc89e1951e17848a", // Darren
		"ab18994049a5448e9ccd006d79350d44", // Dean
		"99e7489994da408f947aaf93e32f8c6a", // Deepak
		"2091911675124249a73d321664ef94a7", // Eoin
		"536d3a5e000945adb7038665781a4aca", // Ethan
		"e58a6b7e06f048d0b83836d55d226b90", // Gareth
		"ddc67d23e7574208a955824103e9805a", // Gautam
		"3e659d26080b4636aa9b1e514e400a60", // Gerhard
		"d16c5ee7505e4403b1f56b3d4d6aadc3", // Graham
		"2680da81de8348a68e1f4dbaa79272f1", // Gregory
		"acbc93229cde47bfb1353667fb084d3c", // Harlan
		"5beea71587234eb6bc7b05a1ba9017af", // Lachie
		"9bce4407ef214076868807687299517e", // Ramon
		"285d1f0973d84678a85be205cbb55033", // Riley
		"094e73cb70ee47778ed42e3599b519dc", // Simon
		"ca1a4fbf6702400a863d60be2fe8062d", // Sumeet
		"86cf55e5b676467687ecb56d9966c2a6", // Travis
		"bd45448dd6f84f9ebd06f369f93f4410", // Troy
		"ec3f1730c4494386accf1e86625bfe6d", // Varun
		"389037d7d2824a97a110e54e43942c15", // Waylon
	},
}

type dialogueRequest struct {
	Model          string         `json:"model"`
	Input          []dialogueTurn `json:"input"`
	Voice          string         `json:"voice"`
	ResponseFormat string         `json:"response_format"`
}

type dialogueTurn struct {
	Text  string `json:"text"`
	Voice string `json:"voice"`
}

// SpeakDialogue speaks turns in one request, OpenRouter's multi-speaker input,
// and returns PCM at speakapp.SampleRate. The top-level voice is the first
// turn's: the endpoint wants one, and every turn names its own.
func (c *Client) SpeakDialogue(ctx context.Context, model string, turns []speakapp.VoicedTurn) ([]byte, error) {
	input := make([]dialogueTurn, len(turns))
	for i, t := range turns {
		input[i] = dialogueTurn(t)
	}
	pcm, rate, err := c.speak(ctx, dialogueRequest{Model: model, Input: input, Voice: input[0].Voice, ResponseFormat: format})
	if err != nil {
		return nil, err
	}
	return resample(pcm, rate, speakapp.SampleRate), nil
}
