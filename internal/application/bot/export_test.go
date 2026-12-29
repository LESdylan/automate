package bot

func CommandRoles() map[string]string {
	out := make(map[string]string)
	for name, spec := range commandTable() {
		out[name] = spec.role.String()
	}
	return out
}

func CallbackRoles() map[string]string {
	out := make(map[string]string)
	for name, spec := range callbackTable() {
		out[name] = spec.role.String()
	}
	return out
}

const HelpText = helpText
