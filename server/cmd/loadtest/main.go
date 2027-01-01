// Rough load test: N users log in, keep a live connection, and write into group chats.
// Measures delivery time from "send" to "received by every other member".
//
//	loadtest -url http://127.0.0.1:8080 -users 50 -group 10 -duration 30s -interval 2s
//
// Users must exist: login prefix + number (load1, load2, ...), same password.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

var (
	base     = flag.String("url", "http://127.0.0.1:8080", "server")
	n        = flag.Int("users", 50, "users")
	group    = flag.Int("group", 10, "people per group chat")
	dur      = flag.Duration("duration", 30*time.Second, "test length")
	interval = flag.Duration("interval", 2*time.Second, "each user sends one message per interval")
	prefix   = flag.String("prefix", "load", "login prefix")
	pw       = flag.String("password", os.Getenv("PORTAL_PASSWORD"), "password")
)

type client struct {
	id    int64
	token string
}

func post(path, token string, body any, out any) error {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", *base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("%s: %d", path, r.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(r.Body).Decode(out)
	}
	return nil
}

func main() {
	flag.Parse()
	clients := make([]client, *n)
	t0 := time.Now()
	var wg sync.WaitGroup
	var loginErr atomic.Int64
	sem := make(chan struct{}, 8)
	for i := range clients {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var out struct {
				Token string
				User  struct{ ID int64 }
			}
			if err := post("/api/login", "", map[string]string{"login": fmt.Sprintf("%s%d", *prefix, i+1), "password": *pw}, &out); err != nil {
				loginErr.Add(1)
				return
			}
			clients[i] = client{out.User.ID, out.Token}
		}(i)
	}
	wg.Wait()
	fmt.Printf("logins: %d ok, %d failed, %v\n", int64(*n)-loginErr.Load(), loginErr.Load(), time.Since(t0).Round(time.Millisecond))
	if loginErr.Load() > 0 {
		os.Exit(1)
	}

	// group chats
	chatOf := make([]int64, *n)
	for g := 0; g < *n; g += *group {
		end := min(g+*group, *n)
		var members []int64
		for i := g; i < end; i++ {
			members = append(members, clients[i].id)
		}
		var c struct{ ID int64 }
		if err := post("/api/chats", clients[g].token, map[string]any{"title": fmt.Sprintf("load %d", g), "kind": "group", "members": members}, &c); err != nil {
			fmt.Println("create chat:", err)
			os.Exit(1)
		}
		for i := g; i < end; i++ {
			chatOf[i] = c.ID
		}
	}

	// live connections
	wsURL := strings.Replace(*base, "http", "ws", 1) + "/api/ws"
	var mu sync.Mutex
	sentAt := map[string]time.Time{}
	var lat []time.Duration
	var received, wsErr atomic.Int64
	ctx, cancel := context.WithTimeout(context.Background(), *dur+15*time.Second)
	defer cancel()
	ready := sync.WaitGroup{}
	for i := range clients {
		ready.Add(1)
		go func(c client) {
			conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {*base}}})
			if err != nil {
				wsErr.Add(1)
				ready.Done()
				return
			}
			conn.SetReadLimit(1 << 20)
			b, _ := json.Marshal(map[string]string{"token": c.token})
			conn.Write(ctx, websocket.MessageText, b)
			ready.Done()
			for {
				_, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				var e struct {
					Type    string
					Message struct {
						Text     string
						SenderID int64
					}
				}
				if json.Unmarshal(data, &e) == nil && e.Type == "message" && e.Message.SenderID != c.id {
					mu.Lock()
					if t, ok := sentAt[e.Message.Text]; ok {
						lat = append(lat, time.Since(t))
					}
					mu.Unlock()
					received.Add(1)
				}
			}
		}(clients[i])
	}
	ready.Wait()
	time.Sleep(500 * time.Millisecond)
	fmt.Printf("live connections: %d ok, %d failed\n", int64(*n)-wsErr.Load(), wsErr.Load())

	var sent, sendErr atomic.Int64
	stop := time.Now().Add(*dur)
	var sw sync.WaitGroup
	for i := range clients {
		sw.Add(1)
		go func(i int) {
			defer sw.Done()
			time.Sleep(time.Duration(i) * *interval / time.Duration(*n)) // spread the load
			for k := 0; time.Now().Before(stop); k++ {
				text := fmt.Sprintf("u%d-m%d", i, k)
				mu.Lock()
				sentAt[text] = time.Now()
				mu.Unlock()
				if err := post(fmt.Sprintf("/api/chats/%d/messages", chatOf[i]), clients[i].token, map[string]string{"text": text}, nil); err != nil {
					sendErr.Add(1)
				} else {
					sent.Add(1)
				}
				time.Sleep(*interval)
			}
		}(i)
	}
	sw.Wait()
	time.Sleep(3 * time.Second)
	cancel()

	expected := sent.Load() * int64(*group-1)
	mu.Lock()
	sort.Slice(lat, func(a, b int) bool { return lat[a] < lat[b] })
	p := func(q float64) time.Duration {
		if len(lat) == 0 {
			return 0
		}
		return lat[int(float64(len(lat)-1)*q)].Round(time.Millisecond)
	}
	fmt.Printf("messages sent: %d (errors %d), deliveries: %d of ~%d expected\n", sent.Load(), sendErr.Load(), received.Load(), expected)
	fmt.Printf("delivery time: median %v, 95%% %v, 99%% %v, max %v\n", p(0.5), p(0.95), p(0.99), p(1))
	mu.Unlock()
}
