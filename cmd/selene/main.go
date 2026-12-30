package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"selene/internal/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, os.Getenv); err != nil {
		log.Printf("selene: %s", err.Error())
		os.Exit(1)
	}
}
