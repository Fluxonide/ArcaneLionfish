package main

import (
	"context"
	"errors"
	"log"

	"arcanelionfish/internal/bot"
)

func main() {
	if err := bot.Run(); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}
