package model

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadData(t *testing.T) []Example {
	b, err := os.ReadFile("../../data/reviews.json")
	if err != nil {
		t.Fatal(err)
	}
	var d []Example
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func trained(t *testing.T) *Model {
	d := loadData(t)
	m, err := Train("sentiment", [2]string{"negative", "positive"}, d[:40], 400, 0.8, 0.001)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTrainingLearnsTheData(t *testing.T) {
	m := trained(t)
	if acc := m.Accuracy(loadData(t)[:40]); acc < 0.95 {
		t.Fatalf("train accuracy %.2f, want >= 0.95", acc)
	}
}

func TestHeldOutAccuracyBeatsChance(t *testing.T) {
	m := trained(t)
	if acc := m.Accuracy(loadData(t)[40:]); acc < 0.7 {
		t.Fatalf("held-out accuracy %.2f, want >= 0.70", acc)
	}
}

func TestPredictsObviousCases(t *testing.T) {
	m := trained(t)
	for text, want := range map[string]string{
		"great quality, love it":             "positive",
		"terrible, arrived damaged and late": "negative",
	} {
		if got := m.Predict(text); got.Label != want || got.Probability < 0.5 {
			t.Errorf("%q => %+v, want %s", text, got, want)
		}
	}
}

func TestSaveAndLoadGiveSamePredictions(t *testing.T) {
	m := trained(t)
	p := filepath.Join(t.TempDir(), "m.json")
	if err := m.Save(p); err != nil {
		t.Fatal(err)
	}
	m2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if m.Predict("fast delivery but poor fabric") != m2.Predict("fast delivery but poor fabric") {
		t.Fatal("loaded model predicts differently")
	}
}

func TestServer(t *testing.T) {
	srv := httptest.NewServer(NewServer(trained(t)).Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/predict", "application/json", strings.NewReader(`{"text":"excellent service, will buy again"}`))
	if err != nil {
		t.Fatal(err)
	}
	var p Prediction
	json.NewDecoder(resp.Body).Decode(&p)
	if resp.StatusCode != 200 || p.Label != "positive" {
		t.Fatalf("status %d, prediction %+v", resp.StatusCode, p)
	}

	resp, _ = http.Post(srv.URL+"/predict", "application/json", strings.NewReader(`{"texts":["love it","awful, broke quickly"]}`))
	var batch struct{ Predictions []Prediction }
	json.NewDecoder(resp.Body).Decode(&batch)
	if len(batch.Predictions) != 2 || batch.Predictions[1].Label != "negative" {
		t.Fatalf("batch = %+v", batch)
	}

	for _, bad := range []string{`not json`, `{}`, `{"text":"a","texts":["b"]}`} {
		resp, _ := http.Post(srv.URL+"/predict", "application/json", strings.NewReader(bad))
		if resp.StatusCode != 400 {
			t.Errorf("%s => %d, want 400", bad, resp.StatusCode)
		}
	}
	if resp, _ := http.Get(srv.URL + "/healthz"); resp.StatusCode != 200 {
		t.Fatal("healthz not 200")
	}
}
