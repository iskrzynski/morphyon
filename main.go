// Morphyon stoi między użytkownikiem a serwerem modeli: przepuszcza ruch bez zmian i zapisuje w bazie, co po kolei robił model.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"morpheon/internal/database"
	"morpheon/internal/panel"
	"morpheon/internal/proxy"
	"morpheon/internal/settings"
	"morpheon/internal/traffic"
)

func main() {
	file := flag.String("settings", "morpheon.json", "plik z ustawieniami")
	base := flag.String("database", "morpheon.db", "plik z bazą")
	panelAddress := flag.String("panel", "127.0.0.1:4101", "adres panelu, tylko na tym komputerze")
	flag.Parse()
	if err := run(*file, *base, *panelAddress); err != nil {
		log.Fatal(err)
	}
}

func run(file, base, panelAddress string) error {
	host, _, err := net.SplitHostPort(panelAddress)
	if err != nil {
		return fmt.Errorf("zły adres panelu: %w", err)
	}
	if !panel.Local(host) {
		return errors.New("panel nie ma HTTPS, więc może działać tylko na 127.0.0.1")
	}
	store, err := settings.Open(file)
	if err != nil {
		return err
	}

	db, err := database.Open(base)
	if err != nil {
		return err
	}
	defer db.Close()

	listening := store.Get().Listen
	requests := traffic.New(store.Get, db.Save)
	forward := proxy.New(
		func() string { return store.Get().Server },
		func(method, path string) bool { return store.Get().Collect && traffic.IsConversation(method, path) },
		requests.Add,
	)

	forward.Say = func(polish string) string { return store.Get().Language.Say(polish) }

	tools, err := net.Listen("tcp", listening)
	if err != nil {
		return fmt.Errorf("Morphyon nie może przyjmować zapytań pod %s (pole listen w pliku %s): %w", listening, file, err)
	}
	admin, err := net.Listen("tcp", panelAddress)
	if err != nil {
		return fmt.Errorf("panel nie może działać pod %s: %w", panelAddress, err)
	}

	// Bez limitu czasu odpowiedzi, bo model może odpowiadać wiele minut.
	servers := map[*http.Server]net.Listener{
		{Handler: forward, ReadHeaderTimeout: 30 * time.Second}:                                   tools,
		{Handler: panel.New(store, requests, db, listening), ReadHeaderTimeout: 30 * time.Second}: admin,
	}
	stopped := make(chan error, len(servers))
	for server, listener := range servers {
		go func() { stopped <- server.Serve(listener) }()
	}
	fmt.Printf("Morphyon działa.\n  Adres dla narzędzi:  http://%s\n  Panel z ustawieniami: http://%s\n", tools.Addr(), admin.Addr())
	if store.Get().Server == "" {
		fmt.Println("Zacznij od wpisania adresu serwera docelowego w panelu.")
	}

	interrupted, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	select {
	case err := <-stopped:
		return err
	case <-interrupted.Done():
	}
	fmt.Println("Kończę. Czekam najwyżej 30 sekund na trwające odpowiedzi.")
	cancel() // drugie Ctrl+C kończy od razu
	grace, done := context.WithTimeout(context.Background(), 30*time.Second)
	defer done()
	for server := range servers {
		if err := server.Shutdown(grace); err != nil {
			log.Printf("przerwano trwające odpowiedzi: %v", err)
		}
	}
	return nil
}
