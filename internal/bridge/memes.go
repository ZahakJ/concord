package bridge

import (
	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/memepack"
)

// The user's own meme templates (internal/memepack): a folder in the data
// directory the meme editor merges with any pack the build bundles. It lives
// beside the database, so an update leaves it alone, and nothing in it is
// ever part of a build. Images reach the page as data URLs over the same
// authenticated call surface as everything else, as attachments do.

// UserMemes lists the templates in the folder whose images are present.
func (b *Bridge) UserMemes() ([]memepack.Template, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return nil, err
	}
	return memepack.List(dir)
}

// UserMemeImage returns one template's image as a data URL.
func (b *Bridge) UserMemeImage(file string) (string, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return "", err
	}
	return memepack.Image(dir, file)
}

// ImportMemes adds a pack (a .zip, or images and an optional manifest.json)
// to the folder and says how many templates it added.
func (b *Bridge) ImportMemes(files []memepack.Upload) (memepack.Result, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return memepack.Result{}, err
	}
	return memepack.Import(dir, files)
}

// RemoveUserMemes deletes the folder and every template in it.
func (b *Bridge) RemoveUserMemes() error {
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	return memepack.RemoveAll(dir)
}
