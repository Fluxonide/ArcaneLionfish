package main

import (
	"context"
	"errors"
	"log"

	"arcanelionfish/internal/bot"
)

func main() {
	log.SetFlags(log.Ltime | log.LUTC)
	log.Print("INFO  Starting ArcaneLionfish")
	if err := bot.Run(); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatalf("ERROR Bot stopped · %v", err)
	}
}
