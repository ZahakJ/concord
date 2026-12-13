//go:build !linux || android

package pathpick

func portalChooser() Chooser { return nil }
