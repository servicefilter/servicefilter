package metadata

import "strings"

type Base struct {
	ID     string
	Config map[string]string
}

func (b Base) GetProperty(names ...string) (string, bool) {
	mdkeys := make(map[string]string, len(b.Config))
	for k := range b.Config {
		mdkeys[strings.ToLower(k)] = k
	}

	for _, k := range names {
		mapK := mdkeys[strings.ToLower(k)]
		if mapK != "" {
			return b.Config[mapK], true
		}
	}

	return "", false
}
