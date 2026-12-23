// Package model is a small bag-of-words logistic-regression text classifier:
// trained with gradient descent, saved as JSON, and served over HTTP.
// It is deliberately simple so the whole ML path (train, save, load, serve)
// fits in a few hundred lines of plain Go.
package model

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"sort"
	"strings"
	"unicode"
)

type Model struct {
	Name    string             `json:"name"`
	Version string             `json:"version"`
	Labels  [2]string          `json:"labels"` // [negative, positive]
	Bias    float64            `json:"bias"`
	Weights map[string]float64 `json:"weights"`
}

type Example struct {
	Text  string `json:"text"`
	Label int    `json:"label"` // 0 or 1
}

type Prediction struct {
	Label       string  `json:"label"`
	Probability float64 `json:"probability"`
}

// Tokens lower-cases text and splits it into words.
func Tokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	})
}

func sigmoid(z float64) float64 { return 1 / (1 + math.Exp(-z)) }

func (m *Model) score(text string) float64 {
	z := m.Bias
	seen := map[string]bool{}
	for _, t := range Tokens(text) {
		if !seen[t] { // binary features: a word counts once per text
			z += m.Weights[t]
			seen[t] = true
		}
	}
	return sigmoid(z)
}

func (m *Model) Predict(text string) Prediction {
	p := m.score(text)
	if p >= 0.5 {
		return Prediction{Label: m.Labels[1], Probability: round(p)}
	}
	return Prediction{Label: m.Labels[0], Probability: round(1 - p)}
}

func round(x float64) float64 { return math.Round(x*1000) / 1000 }

// Train fits weights with batch gradient descent and L2 regularisation.
func Train(name string, labels [2]string, data []Example, epochs int, lr, l2 float64) (*Model, error) {
	if len(data) == 0 {
		return nil, errors.New("no training data")
	}
	m := &Model{Name: name, Version: "1", Labels: labels, Weights: map[string]float64{}}
	feats := make([][]string, len(data))
	for i, ex := range data {
		set := map[string]bool{}
		for _, t := range Tokens(ex.Text) {
			set[t] = true
		}
		for t := range set {
			feats[i] = append(feats[i], t)
			m.Weights[t] += 0
		}
		sort.Strings(feats[i])
	}
	n := float64(len(data))
	for e := 0; e < epochs; e++ {
		grad := map[string]float64{}
		var gb float64
		for i, ex := range data {
			z := m.Bias
			for _, t := range feats[i] {
				z += m.Weights[t]
			}
			diff := sigmoid(z) - float64(ex.Label)
			gb += diff
			for _, t := range feats[i] {
				grad[t] += diff
			}
		}
		m.Bias -= lr * gb / n
		for t, w := range m.Weights {
			m.Weights[t] = w - lr*(grad[t]/n+l2*w)
		}
	}
	return m, nil
}

// Accuracy returns the share of examples the model labels correctly.
func (m *Model) Accuracy(data []Example) float64 {
	if len(data) == 0 {
		return 0
	}
	ok := 0
	for _, ex := range data {
		if (m.score(ex.Text) >= 0.5) == (ex.Label == 1) {
			ok++
		}
	}
	return float64(ok) / float64(len(data))
}

func (m *Model) Save(path string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func Load(path string) (*Model, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Model
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m.Weights == nil {
		return nil, errors.New("model file has no weights")
	}
	return &m, nil
}
