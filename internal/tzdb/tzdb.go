package tzdb

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxTimezoneBytes bounds the maximum byte length of an accepted IANA timezone identifier.
const MaxTimezoneBytes = 128

// embeddedZoneinfoZip is the verbatim pinned IANA Time Zone Database archive
// bundled with Go ($GOROOT/lib/time/zoneinfo.zip, public domain). Loading
// strictly from this embedded archive via time.LoadLocationFromTZData ensures
// neither $ZONEINFO nor host OS /usr/share/zoneinfo or /etc/localtime files can
// alter validation or civil-date conversion across Linux, macOS, and Windows.
//
//go:embed zoneinfo.zip
var embeddedZoneinfoZip []byte

var (
	indexOnce sync.Once
	zipIndex  map[string]*zip.File
	indexErr  error
	locCache  sync.Map // map[string]*time.Location
)

func initIndex() {
	reader, err := zip.NewReader(bytes.NewReader(embeddedZoneinfoZip), int64(len(embeddedZoneinfoZip)))
	if err != nil {
		indexErr = fmt.Errorf("tzdb: open embedded zoneinfo.zip: %w", err)
		return
	}
	idx := make(map[string]*zip.File, len(reader.File))
	for _, f := range reader.File {
		if f.FileInfo().IsDir() {
			continue
		}
		idx[f.Name] = f
	}
	zipIndex = idx
}

func validateIdentifierSyntax(name string) error {
	if name == "" || !utf8.ValidString(name) {
		return errors.New("timezone must be a nonempty valid IANA timezone identifier")
	}
	if len(name) > MaxTimezoneBytes {
		return fmt.Errorf("timezone must be at most %d bytes", MaxTimezoneBytes)
	}
	if strings.TrimSpace(name) != name || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("timezone must not contain surrounding whitespace or control characters")
	}
	if strings.EqualFold(name, "local") {
		return errors.New(`timezone must be an explicit IANA timezone ("Local" is not permitted)`)
	}
	if strings.HasPrefix(name, "/") || strings.Contains(name, "..") || strings.ContainsRune(name, '\\') {
		return errors.New("timezone must be a valid IANA timezone identifier")
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x21 || name[i] > 0x7e {
			return errors.New("timezone must contain only printable ASCII characters")
		}
	}
	return nil
}

// ReadTZData returns the raw TZif bytes for name strictly from the embedded
// pinned IANA zoneinfo archive, never consulting ZONEINFO or host OS files.
func ReadTZData(name string) ([]byte, error) {
	if err := validateIdentifierSyntax(name); err != nil {
		return nil, err
	}
	indexOnce.Do(initIndex)
	if indexErr != nil {
		return nil, indexErr
	}
	f, ok := zipIndex[name]
	if !ok {
		return nil, fmt.Errorf("unknown IANA timezone %q", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("tzdb: open %q: %w", name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("tzdb: read %q: %w", name, err)
	}
	return data, nil
}

// LoadLocation resolves name strictly from the embedded pinned IANA zoneinfo
// database via time.LoadLocationFromTZData. It never calls time.LoadLocation
// and never reads ZONEINFO, /usr/share/zoneinfo, or /etc/localtime.
func LoadLocation(name string) (*time.Location, error) {
	if err := validateIdentifierSyntax(name); err != nil {
		return nil, err
	}
	indexOnce.Do(initIndex)
	if indexErr != nil {
		return nil, indexErr
	}
	if _, ok := zipIndex[name]; !ok {
		return nil, fmt.Errorf("unknown IANA timezone %q", name)
	}
	if name == "UTC" {
		return time.UTC, nil
	}
	if cached, ok := locCache.Load(name); ok {
		return cached.(*time.Location), nil
	}
	data, err := ReadTZData(name)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocationFromTZData(name, data)
	if err != nil || loc == nil {
		return nil, fmt.Errorf("unknown IANA timezone %q", name)
	}
	actual, _ := locCache.LoadOrStore(name, loc)
	return actual.(*time.Location), nil
}

// IsValid reports whether name is a valid IANA timezone identifier in the
// embedded pinned zoneinfo database.
func IsValid(name string) bool {
	_, err := LoadLocation(name)
	return err == nil
}
