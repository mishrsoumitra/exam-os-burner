// Package student reads the staff's list of students and turns one student into
// the block that the exam OS reads. docs/STUDENT-DATA.md describes the format.
//
// The block sits in the last MiB of the drive, outside the signed image, so the
// image is the same on every drive.
package student

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// BlockSize is what is read and written at the start of the last MiB.
	BlockSize = 64 << 10
	magic     = "EXAM-STUDENT 1"
	maxJSON   = 60000
	maxRows   = 50000
	maxCols   = 50
	maxValue  = 1000

	ID   = "student_id"
	Name = "name"
	// Email is optional. Students sign in to the exam server with it.
	Email = "email"
)

// Student holds one row of the list. student_id and name are always there.
type Student map[string]string

var (
	keyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	// Anyone who holds a drive can read it, so nothing that signs a student in
	// may be on it.
	secretRE = regexp.MustCompile(`passw|passcode|passphrase|token|secret|(^|_)(pass|pwd|pin|otp)(_|$)`)
	emailRE  = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	idRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@-]{0,63}$`)
)

// The messages leave values out, because one could be a secret.
func (s Student) validate() error {
	if !idRE.MatchString(s[ID]) {
		return errors.New("student_id is empty, longer than 64 characters, or uses something other than letters, digits and . _ / @ -")
	}
	if s[Name] == "" {
		return errors.New("the student has no name")
	}
	if len(s) > maxCols {
		return fmt.Errorf("there are more than %d columns", maxCols)
	}
	for k, v := range s {
		switch {
		case !keyRE.MatchString(k):
			return fmt.Errorf("the column name %q may only use small letters, digits and _", k)
		case secretRE.MatchString(k):
			return fmt.Errorf("remove the column %s: passwords and tokens must not go on a drive, because anyone who holds it can read them", k)
		case k == Email && v != "" && !emailRE.MatchString(v):
			return errors.New("the email address is not complete")
		case !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl):
			return fmt.Errorf("%s has unreadable characters", k)
		case utf8.RuneCountInString(v) > maxValue:
			return fmt.Errorf("%s is longer than %d characters", k, maxValue)
		}
	}
	return nil
}

// Block returns the BlockSize bytes to store. No student gives an empty block,
// which also removes the student that a used drive held before.
func (s Student) Block() ([]byte, error) {
	out := make([]byte, BlockSize)
	if s == nil {
		return out, nil
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	var j bytes.Buffer
	e := json.NewEncoder(&j)
	e.SetEscapeHTML(false)
	if err := e.Encode(s); err != nil {
		return nil, err
	}
	b := bytes.TrimSuffix(j.Bytes(), []byte("\n"))
	if len(b) > maxJSON {
		return nil, errors.New("the details are too long for the drive")
	}
	h := sha256.Sum256(b)
	copy(out, fmt.Sprintf("%s\n%d\n%x\n%s", magic, len(b), h, b))
	return out, nil
}

// Parse reads a block. It returns nil without an error for an empty one.
func Parse(b []byte) (Student, error) {
	if len(bytes.Trim(b, "\x00")) == 0 {
		return nil, nil
	}
	bad := errors.New("the student details on this drive are damaged")
	p := bytes.SplitN(b, []byte("\n"), 4)
	if len(p) != 4 || string(p[0]) != magic {
		return nil, bad
	}
	n, err := strconv.Atoi(string(p[1]))
	if err != nil || n < 2 || n > maxJSON || n > len(p[3]) {
		return nil, bad
	}
	h := sha256.Sum256(p[3][:n])
	if hex.EncodeToString(h[:]) != string(p[2]) {
		return nil, bad
	}
	var s Student
	if json.Unmarshal(p[3][:n], &s) != nil || s.validate() != nil {
		return nil, bad
	}
	return s, nil
}

// ParseCSV reads the list. One bad row refuses the whole list, so that nobody
// finds out in the exam hall that a student was left out.
func ParseCSV(r io.Reader) ([]Student, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	b = bytes.TrimPrefix(b, []byte("\uFEFF")) // Excel adds this
	if !utf8.Valid(b) {
		return nil, errors.New("save the list as \"CSV UTF-8\" and try again")
	}
	c := csv.NewReader(bytes.NewReader(b))
	head, err := c.Read()
	if err != nil {
		return nil, errors.New("the list is empty or is not a CSV file")
	}
	for i, h := range head {
		head[i] = strings.ToLower(strings.TrimSpace(h))
		if !keyRE.MatchString(head[i]) {
			return nil, fmt.Errorf("the column name %q may only use letters, digits and _", h)
		}
		if slices.Contains(head[:i], head[i]) {
			return nil, fmt.Errorf("the column %s is there twice", h)
		}
	}
	if !slices.Contains(head, ID) || !slices.Contains(head, Name) {
		return nil, errors.New("the list needs the columns student_id and name")
	}
	var all []Student
	seen, emails := map[string]int{}, map[string]int{}
	for {
		row, err := c.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the list cannot be read: %w", err)
		}
		line, _ := c.FieldPos(0)
		s := Student{}
		for i, v := range row {
			s[head[i]] = strings.TrimSpace(v)
		}
		if _, err := s.Block(); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if first, dup := seen[s[ID]]; dup {
			return nil, fmt.Errorf("line %d: student %s is already on line %d", line, s[ID], first)
		}
		seen[s[ID]] = line
		if e := strings.ToLower(s[Email]); e != "" {
			if first, dup := emails[e]; dup {
				return nil, fmt.Errorf("line %d has the same email address as line %d", line, first)
			}
			emails[e] = line
		}
		if all = append(all, s); len(all) > maxRows {
			return nil, fmt.Errorf("the list has more than %d students", maxRows)
		}
	}
	if len(all) == 0 {
		return nil, errors.New("the list has no students")
	}
	return all, nil
}
