package service

import "os"

// definitionHolder is a platform whose service definition lives in its
// service manager rather than in a file at lay.Plist: Windows, where it is the
// service's configuration in the SCM and lay.Plist is "". Install and Uninstall
// reach the definition through the helpers below, which ask the holder or
// read the file, so the file-based platforms keep their exact behaviour.
type definitionHolder interface {
	// Defined reports whether the service manager has the definition.
	Defined(sys System) bool
	// Definition is the definition's text, what PlaceDefinition was given.
	Definition(sys System) (string, error)
	// RemoveDefinition deletes it and names what went ("" when nothing was there).
	RemoveDefinition(sys System) (string, error)
}

// defined reports whether a service definition is in place.
func defined(sys System, lay Layout, plat Platform) bool {
	if h, ok := plat.(definitionHolder); ok {
		return h.Defined(sys)
	}
	return exists(lay.Plist)
}

// readDefinition is the definition in place, for a rollback to put back.
func readDefinition(sys System, lay Layout, plat Platform) (string, error) {
	if h, ok := plat.(definitionHolder); ok {
		if !h.Defined(sys) {
			return "", os.ErrNotExist
		}
		return h.Definition(sys)
	}
	b, err := os.ReadFile(lay.Plist)
	return string(b), err
}

// restoreDefinition puts a definition readDefinition read back in place.
func restoreDefinition(sys System, lay Layout, plat Platform, text string) error {
	if _, ok := plat.(definitionHolder); ok {
		return plat.PlaceDefinition(sys, lay, text)
	}
	return writeAtomic(lay.Plist, []byte(text), 0o644)
}

// removeDefinition takes the definition away and names what went, "" when
// nothing did.
func removeDefinition(sys System, lay Layout, plat Platform) (string, error) {
	if h, ok := plat.(definitionHolder); ok {
		return h.RemoveDefinition(sys)
	}
	if lay.Plist == "" || !exists(lay.Plist) {
		return "", nil
	}
	if err := os.RemoveAll(lay.Plist); err != nil {
		return "", err
	}
	return lay.Plist, nil
}
