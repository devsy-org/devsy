package goal

import (
	"html/template"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type reportPicture struct {
	Page   string
	Before string
	After  string
	Diff   string
	Gate   Gate
}

type reportAttempt struct {
	Patch    string
	Plan     string
	Title    string
	Attempt  *Attempt
	Gates    []Gate
	Pictures []reportPicture
}

type reportData struct {
	Record   *Record
	Attempts []reportAttempt
}

var reportTemplate = template.Must(template.New("report").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>{{.Record.ID}}: {{.Record.Outcome}}</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>
body{font:15px/1.5 system-ui,sans-serif;margin:0;background:#f6f5f2;color:#1d1d1b}
main{max-width:1100px;margin:0 auto;padding:32px 20px}
h1{font-size:26px;margin:0 0 4px}h2{font-size:19px;margin:36px 0 8px}
.outcome{display:inline-block;padding:3px 12px;border-radius:99px;font-weight:600;color:#fff}
.delivered{background:#1f7a4d}.rejected{background:#b3261e}.needs_person{background:#9a6700}
details{margin:10px 0}summary{cursor:pointer;font-weight:600}
pre{white-space:pre-wrap;overflow-wrap:anywhere;background:#fff;border:1px solid #dcd9d2;border-radius:8px;padding:12px}
table{border-collapse:collapse;width:100%;background:#fff;border:1px solid #dcd9d2}
td,th{padding:6px 10px;border-bottom:1px solid #eceae4;text-align:left;vertical-align:top}
.pass{color:#1f7a4d;font-weight:600}.fail{color:#b3261e;font-weight:600}
.shots{display:grid;grid-template-columns:repeat(3,1fr);gap:12px;margin:10px 0 22px}
.shots img{width:100%;border:1px solid #cfccc4;background:#fff}
.shots figure{margin:0}.shots figcaption{font-size:13px;color:#5d5b55}
small{color:#5d5b55}
</style></head><body><main>
<h1>{{.Record.Goal}}</h1>
<p><span class="outcome {{.Record.Outcome}}">{{.Record.Outcome}}</span>
<small>task {{.Record.ID}} · written by {{.Record.Writer}} · {{.Record.Attempts}} attempt(s) · base {{printf "%.10s" .Record.BaseCommit}}{{if .Record.Commit}} · commit {{printf "%.10s" .Record.Commit}} on {{.Record.Branch}}{{end}}</small></p>
<pre>{{.Record.Reason}}{{if .Record.Question}}

Question: {{.Record.Question}}{{end}}</pre>
{{if .Record.Deployment}}<p>Deploy target: {{.Record.Deployment.Target}}, release {{.Record.Deployment.Release}}{{if .Record.Deployment.Promoted}}, live{{end}}{{if .Record.Deployment.RolledBack}}, rolled back{{end}}</p>{{end}}
{{range .Attempts}}
<h2>{{.Title}}</h2>
{{if .Attempt}}<p><small>The agent exited {{.Attempt.AgentExit}} and said: {{.Attempt.AgentSaid}}. This is a claim, not evidence.{{if .Attempt.Files}} Files changed: {{range .Attempt.Files}}{{.}} {{end}}{{end}}</small></p>{{end}}
<table><tr><th>Result</th><th>What had to be true</th><th>Checked by</th><th>Detail</th><th>Evidence</th></tr>
{{range .Gates}}<tr><td class="{{if .Passed}}pass{{else}}fail{{end}}">{{if .Passed}}pass{{else}}FAIL{{end}}</td><td>{{.Name}}</td><td>{{.Checker}}</td><td>{{.Detail}}</td><td>{{range .Evidence}}<a href="{{.Path}}">{{.Path}}</a><br>{{end}}</td></tr>
{{end}}</table>
{{if .Plan}}<details open><summary>The checks the planner wrote for this goal</summary><pre>{{.Plan}}</pre></details>{{end}}
{{if .Patch}}<details><summary>The change this attempt made</summary><pre>{{.Patch}}</pre></details>{{end}}
{{range .Pictures}}
<h3>{{.Page}} <small class="{{if .Gate.Passed}}pass{{else}}fail{{end}}">{{.Gate.Name}}: {{.Gate.Detail}}</small></h3>
<div class="shots">
<figure><img src="{{.Before}}" alt="before"><figcaption>Before</figcaption></figure>
<figure><img src="{{.After}}" alt="after"><figcaption>After</figcaption></figure>
<figure><img src="{{.Diff}}" alt="difference"><figcaption>Difference in red</figcaption></figure>
</div>
{{end}}
{{end}}
</main></body></html>
`))

func writeReport(record *Record, dir string) error {
	data := reportData{Record: record}
	baseline := reportAttempt{Title: "Before the change", Plan: readText(filepath.Join(dir, "baseline", "plan.json"))}
	byNumber := map[int]*reportAttempt{}
	var order []*reportAttempt
	for i := range record.AttemptLog {
		entry := &reportAttempt{
			Title:   "Attempt " + strconv.Itoa(record.AttemptLog[i].Number),
			Attempt: &record.AttemptLog[i],
			Patch:   readText(filepath.Join(dir, "attempt-"+strconv.Itoa(record.AttemptLog[i].Number), "change.patch")),
		}
		byNumber[record.AttemptLog[i].Number] = entry
		order = append(order, entry)
	}
	for _, gate := range record.Gates {
		entry, ok := byNumber[gate.Attempt]
		if !ok {
			baseline.Gates = append(baseline.Gates, gate)
			continue
		}
		entry.Gates = append(entry.Gates, gate)
		if len(gate.Evidence) == 3 && strings.HasSuffix(gate.Evidence[2].Path, ".diff.png") {
			page := gate.Name[strings.LastIndex(gate.Name, ": ")+2:]
			entry.Pictures = append(entry.Pictures, reportPicture{
				Page: page, Before: gate.Evidence[0].Path, After: gate.Evidence[1].Path,
				Diff: gate.Evidence[2].Path, Gate: gate,
			})
		}
	}
	data.Attempts = append(data.Attempts, baseline)
	for _, entry := range order {
		data.Attempts = append(data.Attempts, *entry)
	}
	f, err := os.Create(filepath.Join(dir, "report.html"))
	if err != nil {
		return err
	}
	defer f.Close()
	return reportTemplate.Execute(f, data)
}

const reportTextLimit = 200 * 1024

func readText(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(raw) > reportTextLimit {
		return string(raw[:reportTextLimit]) + "\n... cut; the whole file is in the evidence folder"
	}
	return string(raw)
}
