package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type standinOp struct {
	When        string          `json:"when,omitempty"`
	Unless      string          `json:"unless,omitempty"`
	Agent       string          `json:"agent,omitempty"`
	Write       *standinWrite   `json:"write,omitempty"`
	InsertAfter *standinInsert  `json:"insertAfter,omitempty"`
	Replace     *standinReplace `json:"replace,omitempty"`
	Sleep       string          `json:"sleep,omitempty"`
	Exit        *int            `json:"exit,omitempty"`
}

type standinWrite struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type standinInsert struct {
	Path  string `json:"path"`
	After string `json:"after"`
	Text  string `json:"text"`
}

type standinReplace struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

func cmdStandin(args []string) error {
	fs := flag.NewFlagSet("standin", flag.ContinueOnError)
	fixtures := fs.String("fixtures", "", "directory with one JSON file of edits per task")
	as := fs.String("as", "", "agent name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	task := regexp.MustCompile(`-a\d+$`).ReplaceAllString(os.Getenv("DEVSY_TASK_ID"), "")
	feedback := os.Getenv("DEVSY_FEEDBACK")
	raw, err := os.ReadFile(filepath.Join(*fixtures, task+".json"))
	if err != nil {
		return err
	}
	var ops []standinOp
	if err := json.Unmarshal(raw, &ops); err != nil {
		return err
	}
	if work, err := time.ParseDuration(os.Getenv("TEAMPLAN_STANDIN_WORK")); err == nil {
		time.Sleep(work)
	}
	for _, op := range ops {
		if op.Agent != "" && op.Agent != *as {
			continue
		}
		if op.When != "" && !regexp.MustCompile(op.When).MatchString(feedback) {
			continue
		}
		if op.Unless != "" && regexp.MustCompile(op.Unless).MatchString(feedback) {
			continue
		}
		if err := applyStandinOp(op); err != nil {
			return err
		}
	}
	fmt.Printf("%s finished %s\n", *as, task)
	return nil
}

func applyStandinOp(op standinOp) error {
	switch {
	case op.Sleep != "":
		d, err := time.ParseDuration(op.Sleep)
		if err != nil {
			return err
		}
		time.Sleep(d)
	case op.Exit != nil:
		os.Exit(*op.Exit)
	case op.Write != nil:
		if err := os.MkdirAll(filepath.Dir(op.Write.Path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(op.Write.Path, []byte(op.Write.Content), 0o644)
	case op.InsertAfter != nil:
		return editFile(op.InsertAfter.Path, op.InsertAfter.After, op.InsertAfter.After+op.InsertAfter.Text)
	case op.Replace != nil:
		return editFile(op.Replace.Path, op.Replace.Old, op.Replace.New)
	}
	return nil
}

func editFile(file, old, replacement string) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	text := string(raw)
	if !strings.Contains(text, old) {
		return errors.New("stand-in agent cannot find the text to edit in " + file)
	}
	return os.WriteFile(file, []byte(strings.Replace(text, old, replacement, 1)), 0o644)
}
