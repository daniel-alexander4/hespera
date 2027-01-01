package playback

import "strings"

func set(values ...string) map[string]bool {
	m := make(map[string]bool, len(values))
	for _, v := range values {
		if k := strings.ToLower(strings.TrimSpace(v)); k != "" {
			m[k] = true
		}
	}
	return m
}

// profiles is the immutable table of known client capabilities. Built once at
// init and only read thereafter, so it is safe to share.
//
// Codec sets are deliberately conservative: only combinations confidently
// playable in <video> are listed, so anything omitted fails safe to transcode.
var profiles = map[string]ClientProfile{
	"web-chrome": {
		Name: "web-chrome",
		Containers: map[string]ContainerCaps{
			"mp4":  {Video: set("h264"), Audio: set("aac")},
			"webm": {Video: set("vp8", "vp9", "av1"), Audio: set("opus", "vorbis")},
		},
		RemuxTarget: "mp4", MaxWidth: 3840, MaxHeight: 2160, MaxBitrateBPS: 40_000_000,
		CompatProtocol: ProtocolHLS, AllowTextSidecar: true,
	},
	"web-firefox": {
		Name: "web-firefox",
		Containers: map[string]ContainerCaps{
			"mp4":  {Video: set("h264"), Audio: set("aac")},
			"webm": {Video: set("vp8", "vp9", "av1"), Audio: set("opus", "vorbis")},
		},
		RemuxTarget: "mp4", MaxWidth: 3840, MaxHeight: 2160, MaxBitrateBPS: 40_000_000,
		CompatProtocol: ProtocolHLS, AllowTextSidecar: true,
	},
	"web-safari": {
		Name: "web-safari",
		Containers: map[string]ContainerCaps{
			"mp4": {Video: set("h264", "hevc"), Audio: set("aac", "ac3", "eac3")},
		},
		RemuxTarget: "mp4", MaxWidth: 3840, MaxHeight: 2160, MaxBitrateBPS: 40_000_000,
		CompatProtocol: ProtocolHLS, AllowTextSidecar: true,
	},
	// The Roku TV app (roku/): what every Roku plays. What only some play, the
	// app asks the device about and names in ?can= (WithCodecs). No RemuxTarget:
	// the remux stream can't be seeked, and a Roku reads MKV itself. 720 lines,
	// which the household's server can encode in real time.
	RokuKey: {
		Name: RokuKey,
		Containers: map[string]ContainerCaps{
			"mkv": {Video: set("h264"), Audio: set("aac", "mp3", "flac", "vorbis", "opus", "alac", "pcm_s16le")},
			"mp4": {Video: set("h264"), Audio: set("aac", "mp3", "alac", "pcm_s16le")},
			"m4v": {Video: set("h264"), Audio: set("aac", "mp3", "alac", "pcm_s16le")},
			"mov": {Video: set("h264"), Audio: set("aac", "mp3", "alac", "pcm_s16le")},
		},
		MaxWidth: 1920, MaxHeight: 1088, MaxBitrateBPS: 40_000_000,
		CompatProtocol: ProtocolHLS, AllowTextSidecar: true, HLSMaxHeight: 720,
	},
}

// RokuKey is the profile the Roku TV app names in ?client=.
const RokuKey = "roku"

// rokuOptional is what a Roku may be able to play, by container: the only codecs
// ?can= can add.
var rokuOptional = map[string]ContainerCaps{
	"mkv": {Video: set("hevc"), Audio: set("ac3", "eac3", "dts")},
	"mp4": {Video: set("hevc"), Audio: set("ac3", "eac3")},
	"m4v": {Video: set("hevc"), Audio: set("ac3", "eac3")},
	"mov": {Video: set("hevc"), Audio: set("ac3", "eac3")},
}

// WithCodecs is p plus the codecs the device says it can play, a comma-separated
// list. Only the Roku profile takes any, and only the ones in rokuOptional; the
// rest are ignored, so an unknown name converts. p itself is shared and is never
// changed.
func (p ClientProfile) WithCodecs(can string) ClientProfile {
	if p.Name != RokuKey || can == "" {
		return p
	}
	named := set(strings.Split(can, ",")...)
	containers := make(map[string]ContainerCaps, len(p.Containers))
	for name, caps := range p.Containers {
		containers[name] = ContainerCaps{
			Video: withNamed(caps.Video, rokuOptional[name].Video, named),
			Audio: withNamed(caps.Audio, rokuOptional[name].Audio, named),
		}
	}
	p.Containers = containers
	return p
}

func withNamed(have, optional, named map[string]bool) map[string]bool {
	out := make(map[string]bool, len(have)+len(optional))
	for c := range have {
		out[c] = true
	}
	for c := range optional {
		if named[c] {
			out[c] = true
		}
	}
	return out
}

const defaultProfileKey = "web-chrome"

// Profile returns the client profile for an explicit hint, else one inferred
// from the User-Agent. The bool is false when neither matched and the default
// (web-chrome) was substituted — callers may surface ReasonUnknownClientFallback.
func Profile(clientHint, userAgent string) (ClientProfile, bool) {
	if key, ok := ClientKey(clientHint); ok {
		return profiles[key], true
	}
	if p, ok := profiles[inferFromUA(userAgent)]; ok {
		return p, true
	}
	return profiles[defaultProfileKey], false
}

// ClientKey normalizes an explicit client hint and reports whether it names a
// known profile. A playback session uses it to carry the hint onto the stream
// URLs it emits, so a stream request — which re-derives the profile itself —
// plans for the same client the session did even when its User-Agent matches
// nothing (a non-browser client would otherwise fall back to web-chrome).
func ClientKey(hint string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(hint))
	if key == "" {
		return "", false
	}
	if _, ok := profiles[key]; !ok {
		return "", false
	}
	return key, true
}

func inferFromUA(ua string) string {
	s := strings.ToLower(ua)
	switch {
	case strings.Contains(s, "firefox"):
		return "web-firefox"
	case strings.Contains(s, "safari") && !strings.Contains(s, "chrome") && !strings.Contains(s, "chromium"):
		return "web-safari"
	case strings.Contains(s, "chrome"), strings.Contains(s, "chromium"), strings.Contains(s, "edg"):
		return "web-chrome"
	default:
		return ""
	}
}
