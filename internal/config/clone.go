package config

// Clone 深拷贝所有切片与草稿指针，确保对外发布的配置快照不可变。
func (c *Config) Clone() *Config {
	if c == nil {
		return Default()
	}
	n := *c
	n.Glossary = append([]Term{}, c.Glossary...)
	n.UserFonts = append([]UserFont{}, c.UserFonts...)
	if c.GlossaryRows != nil {
		rows := append([]Term{}, (*c.GlossaryRows)...)
		n.GlossaryRows = &rows
	}
	n.Rules.Presets = append([]RulePreset{}, c.Rules.Presets...)
	for i := range n.Rules.Presets {
		if p := c.Rules.Presets[i].DraftText; p != nil {
			value := *p
			n.Rules.Presets[i].DraftText = &value
		}
	}
	return &n
}
