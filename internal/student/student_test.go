package student

import (
	"bytes"
	"flag"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write docs/sample-block.bin")

func sample(t *testing.T) []Student {
	f, err := os.Open("../../docs/sample-students.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l, err := ParseCSV(f)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestSample(t *testing.T) {
	l := sample(t)
	if len(l) != 5 || l[0][ID] != "S-0001" || l[2][Name] != "Student, Third" || l[1]["test_id"] != "DEMO" {
		t.Fatal(l)
	}
	for _, s := range l {
		b, err := s.Block()
		if err != nil || len(b) != BlockSize {
			t.Fatal(err)
		}
		if got, err := Parse(b); err != nil || !maps.Equal(got, s) {
			t.Fatal(got, err)
		}
	}
	// The exam OS tests its reader with this file, so it must never drift.
	b, _ := l[0].Block()
	if *update {
		os.WriteFile("../../docs/sample-block.bin", b, 0o644)
	}
	if want, err := os.ReadFile("../../docs/sample-block.bin"); err != nil || !bytes.Equal(b, want) {
		t.Fatal("the format changed: docs/sample-block.bin differs", err)
	}
}

func TestEmptyBlock(t *testing.T) {
	b, err := Student(nil).Block()
	if err != nil || !bytes.Equal(b, make([]byte, BlockSize)) {
		t.Fatal(err)
	}
	if s, err := Parse(b); s != nil || err != nil {
		t.Fatal(s, err)
	}
}

func TestDamagedBlocks(t *testing.T) {
	b, _ := sample(t)[0].Block()
	for name, f := range map[string]func([]byte) []byte{
		"changed name":  func(b []byte) []byte { return bytes.Replace(b, []byte("Example"), []byte("Exemple"), 1) },
		"other version": func(b []byte) []byte { b[13] = '2'; return b },
		"huge length":   func(b []byte) []byte { return append([]byte("EXAM-STUDENT 1\n99999999\n"), b...) },
		"negative":      func(b []byte) []byte { return append([]byte("EXAM-STUDENT 1\n-5\nx\n"), b...) },
		"cut":           func(b []byte) []byte { return b[:20] },
		"rubbish":       func(b []byte) []byte { return bytes.Repeat([]byte{0xEE}, BlockSize) },
	} {
		if s, err := Parse(f(bytes.Clone(b))); err == nil {
			t.Error(name, "was accepted:", s)
		}
	}
}

func TestBadLists(t *testing.T) {
	many := "student_id,name"
	for i := range 49 {
		many += fmt.Sprintf(",c%d", i)
	}
	for name, c := range map[string]struct{ csv, want string }{
		"empty":            {"", "empty"},
		"heading only":     {"student_id,name\n", "no students"},
		"no name column":   {"student_id\nA\n", "needs the columns"},
		"twice":            {"student_id,name\nA,x\nB,y\nA,z\n", "line 4: student A is already on line 2"},
		"no number":        {"student_id,name\n,x\n", "line 2: student_id"},
		"no name":          {"student_id,name\nA, \n", "line 2: the student has no name"},
		"column twice":     {"student_id,name,NAME\nA,x,y\n", "twice"},
		"bad column":       {"student_id,name,my col\nA,x,y\n", "column name"},
		"too many columns": {many + "\n", "line 2: there are more than 50 columns"},
		"missing cell":     {"student_id,name\nA\n", "cannot be read"},
		"line break":       {"student_id,name\nA,\"x\ny\"\n", "unreadable"},
		"long value":       {"student_id,name\nA," + strings.Repeat("x", 1001) + "\n", "longer than 1000"},
		"not UTF-8":        {"student_id,name\nA,\xe9\n", "CSV UTF-8"},
		"password":         {"student_id,name,Password\nA,x,hunter2\n", "remove the column password"},
		"token":            {"student_id,name,identity_token\nA,x,y\n", "remove the column identity_token"},
		"pin":              {"student_id,name,exam_pin\nA,x,1\n", "remove the column exam_pin"},
		"half an email":    {"student_id,name,email\nA,x,a@\n", "line 2: the email"},
		"email twice":      {"student_id,name,email\nA,x,a@example.org\nB,y,A@example.org\n", "line 3 has the same email address as line 2"},
		"formula number":   {"student_id,name\n=1,x\n", "student_id"},
	} {
		csv := c.csv
		if name == "too many columns" {
			csv += "A" + strings.Repeat(",x", 50) + "\n"
		}
		if _, err := ParseCSV(strings.NewReader(csv)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Error(name, err)
		}
	}
	l, err := ParseCSV(strings.NewReader("student_id,name,email,shopping_centre,passport_country\nA,x,a@example.org,y,z\nB,x,,,\n"))
	if err != nil || l[0][Email] != "a@example.org" {
		t.Error("a good list was refused", l, err)
	}
	if b, err := l[0].Block(); err != nil || !bytes.Contains(b, []byte(`"email":"a@example.org"`)) {
		t.Error("the email is not on the drive", err)
	}
	if _, err := (Student{ID: "A", Name: "x", "token": "y"}).Block(); err == nil {
		t.Error("a token got into a block")
	}
	if l, err := ParseCSV(strings.NewReader("\uFEFFStudent_ID, Name \r\n A , x \r\n")); err != nil || l[0][ID] != "A" || l[0][Name] != "x" {
		t.Error("an Excel file was refused", l, err)
	}
}
