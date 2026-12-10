package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

type genreStore struct {
	dir string
}

func openGenreStore(root string, uid int64) (genreStore, error) {
	if uid <= 0 {
		return genreStore{}, errors.New("invalid library account")
	}
	account := sha256.Sum256([]byte(strconv.FormatInt(uid, 10)))
	store := genreStore{dir: filepath.Join(root, hex.EncodeToString(account[:]))}
	return store, os.MkdirAll(store.dir, 0700)
}

func genreCacheKey(t track) string {
	title, artist := trackIdentity(t)
	identity := struct {
		ID            catalogID
		Title, Artist string
		DurationMS    int
		Albums        []string
	}{ID: t.ID, Title: title, Artist: artist, DurationMS: t.DurationMS}
	for _, album := range t.Albums {
		identity.Albums = append(identity.Albums, album.Title)
	}
	data, _ := json.Marshal(identity)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func (s genreStore) lookup(key string) (string, bool, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, key+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var genre string
	if err := json.Unmarshal(data, &genre); err != nil {
		return "", false, err
	}
	return genre, true, nil
}

func (s genreStore) save(key, genre string) error {
	data, err := json.Marshal(genre)
	if err != nil {
		return err
	}
	return writePrivateFile(filepath.Join(s.dir, key+".json"), data)
}
