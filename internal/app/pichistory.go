package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// Past profile pictures (Settings, Your profile): the account's own earlier
// pictures, newest first, so a member can go back to one.
//
// PRIVACY. The history is this device's alone. It is kept in the encrypted
// store under one local setting and never leaves it: not in the profile
// record, not in a guild's state or sync answer, not in the device hello.
// Publishing old pictures would publish a history the member replaced on
// purpose. (The account's private lane to its other devices, the chat-prefs
// record on the Notes self-group, carries small records; twelve pictures of
// up to 64 KiB each do not belong in it, so each device keeps its own.)
//
// What goes in: the picture a change replaced, whenever this device changes
// the account's picture (SetProfile, Use this name and picture, going back
// to a past picture). Each entry passes the profile picture's own checks;
// the list is capped by count and each entry by the profile picture's size.

const (
	pictureHistoryKey = "profile_picture_history"
	maxPictureHistory = 12
)

type pictureHistoryEntry struct {
	Image string `json:"image"`
	At    int64  `json:"at"`
}

// PastPicture is one entry as the settings page shows it. ID is a digest of
// the picture, stable across launches.
type PastPicture struct {
	ID    string `json:"id"`
	Image string `json:"image"`
	At    int64  `json:"at"`
}

func pictureID(uri string) string {
	sum := sha256.Sum256([]byte(uri))
	return hex.EncodeToString(sum[:12])
}

func (s *Service) pictureHistory() []pictureHistoryEntry {
	raw, _ := s.store.GetSetting(pictureHistoryKey)
	if raw == "" {
		return nil
	}
	var list []pictureHistoryEntry
	if json.Unmarshal([]byte(raw), &list) != nil {
		return nil
	}
	out := list[:0]
	for _, e := range list {
		if e.Image != "" && len(e.Image) <= maxAvatarBytes && validImageDataURI(e.Image, maxAvatarBytes) {
			out = append(out, e)
		}
	}
	if len(out) > maxPictureHistory {
		out = out[:maxPictureHistory]
	}
	return out
}

func (s *Service) savePictureHistory(list []pictureHistoryEntry) error {
	if len(list) > maxPictureHistory {
		list = list[:maxPictureHistory]
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return s.store.SetSetting(pictureHistoryKey, string(raw))
}

// notePastPicture records prev, the picture a change is replacing, unless
// the change keeps it. Called with profileMu held, before the new picture is
// written; a picture that fails the checks is not kept.
func (s *Service) notePastPicture(prev, next string) {
	if prev == "" || prev == next || len(prev) > maxAvatarBytes || !validImageDataURI(prev, maxAvatarBytes) {
		return
	}
	list := s.pictureHistory()
	out := []pictureHistoryEntry{{Image: prev, At: time.Now().Unix()}}
	for _, e := range list {
		if e.Image != prev && e.Image != next {
			out = append(out, e)
		}
	}
	_ = s.savePictureHistory(out)
}

// PastPictures lists this device's past profile pictures, newest first.
func (s *Service) PastPictures() []PastPicture {
	list := s.pictureHistory()
	out := make([]PastPicture, 0, len(list))
	for _, e := range list {
		out = append(out, PastPicture{ID: pictureID(e.Image), Image: e.Image, At: e.At})
	}
	return out
}

// UsePastPicture makes a past picture the account's picture again: an
// ordinary profile change, announced like any other. The picture it
// replaces goes into the history in its place.
func (s *Service) UsePastPicture(id string) error {
	for _, e := range s.pictureHistory() {
		if pictureID(e.Image) == id {
			img := e.Image
			return s.setOwnNameAvatar(nil, &img)
		}
	}
	return fmt.Errorf("app: that picture is no longer in your history")
}

// ForgetPastPicture removes one picture from the history.
func (s *Service) ForgetPastPicture(id string) error {
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	list := s.pictureHistory()
	out := list[:0]
	for _, e := range list {
		if pictureID(e.Image) != id {
			out = append(out, e)
		}
	}
	return s.savePictureHistory(out)
}
