package muse

import "github.com/AaronFeledy/claude-usage-widget/server/internal/usage"

const maxChecked = 12

// attachAuth reports the selected candidate, or why none could be used: any
// cookie that existed but was refused or past its expiry makes it expired.
func attachAuth(data usage.UsageData, candidates []candidate, selected *candidate) usage.UsageData {
	state := "signed_out"
	var source *usage.AuthSource
	if selected != nil {
		state = "signed_in"
		value := selected.source
		source = &value
	} else {
		for _, checked := range candidates {
			if checked.status == "expired" {
				state = "expired"
				value := checked.source
				source = &value
				break
			}
		}
	}
	data.Auth = usage.NewAuth(providerName, state, source)
	for _, checked := range candidates[:min(len(candidates), maxChecked)] {
		data.Auth.Checked = append(data.Auth.Checked, usage.AuthChecked{Kind: checked.source.Kind, Name: checked.source.Name, Status: checked.status})
	}
	data.NeedsReauth = state != "signed_in"
	data.ReauthCommand = nil
	if data.NeedsReauth {
		message := authError(state, source)
		data.Error = &message
	}
	return data
}

func authError(state string, source *usage.AuthSource) string {
	if state == "signed_out" || source == nil {
		return "Not signed in to muse.ai. Sign in at muse.ai in a browser."
	}
	switch source.Kind {
	case "browser":
		return "Your " + source.Name + " sign-in to muse.ai expired. Sign in at muse.ai in " + source.Name + " again."
	case "desktop":
		if source.Name == "browser" {
			return "The browser sign-in shared by Headroom expired. Sign in at muse.ai again."
		}
		return "The " + source.Name + " sign-in shared by Headroom expired. Sign in at muse.ai in " + source.Name + " again."
	default:
		return "The muse.ai sign-in expired. Sign in at muse.ai again."
	}
}
