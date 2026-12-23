// Command train fits the sentiment model on a labelled dataset, prints its
// accuracy on held-out examples, and writes the weights as JSON.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/ashokjangra1003/modelserve-operator/internal/model"
)

func main() {
	in := flag.String("data", "data/reviews.json", "labelled examples: [{\"text\":...,\"label\":0|1}]")
	out := flag.String("out", "models/sentiment.json", "where to write the model")
	epochs := flag.Int("epochs", 400, "gradient-descent epochs")
	lr := flag.Float64("lr", 0.8, "learning rate")
	l2 := flag.Float64("l2", 0.001, "L2 regularisation")
	holdout := flag.Float64("holdout", 0.2, "share of data kept for testing")
	flag.Parse()

	b, err := os.ReadFile(*in)
	if err != nil {
		log.Fatal(err)
	}
	var data []model.Example
	if err := json.Unmarshal(b, &data); err != nil {
		log.Fatal(err)
	}
	cut := int(float64(len(data)) * (1 - *holdout))
	train, test := data[:cut], data[cut:]
	m, err := model.Train("sentiment", [2]string{"negative", "positive"}, train, *epochs, *lr, *l2)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("trained on %d examples, vocabulary %d words\n", len(train), len(m.Weights))
	fmt.Printf("train accuracy %.2f, held-out accuracy %.2f (%d examples)\n", m.Accuracy(train), m.Accuracy(test), len(test))
	if err := m.Save(*out); err != nil {
		log.Fatal(err)
	}
	fmt.Println("saved", *out)
}
