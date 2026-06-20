package template

import "fmt"

// Registry resolves logical template keys to provider-specific IDs and preview
// text. Flow ID overrides come from env at startup (see config.MSG91FlowOverrides).
type Registry struct {
	msg91Flows map[Key]string
}

// NewRegistry returns a registry with optional MSG91 flow-id overrides per key.
func NewRegistry(msg91Flows map[Key]string) *Registry {
	if msg91Flows == nil {
		msg91Flows = map[Key]string{}
	}
	return &Registry{msg91Flows: msg91Flows}
}

// SMSTemplate returns catalog metadata for key.
func (r *Registry) SMSTemplate(key Key) (SMSTemplate, error) {
	return Lookup(key)
}

// Preview renders the DLT preview text with vars (for fake/dev logging).
func (r *Registry) Preview(key Key, vars map[string]string) (string, error) {
	t, err := Lookup(key)
	if err != nil {
		return "", err
	}
	return Render(t.PreviewText, vars), nil
}

// MSG91FlowID returns the configured MSG91 flow/template id for key.
func (r *Registry) MSG91FlowID(key Key) (string, error) {
	if id, ok := r.msg91Flows[key]; ok && id != "" {
		return id, nil
	}
	return "", fmt.Errorf("msg91 flow id not configured for template %q (set %s)", key, EnvVarForKey(key))
}
