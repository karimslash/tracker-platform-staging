// Command simulator is a separate process that pretends to be hardware: it opens a real
// TCP connection to the listener and speaks GT06 over the wire, byte for byte.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

type device struct {
	IMEI  string `json:"imei"`
	Plate string `json:"plate"`
	Model string `json:"model"`
}

const (
	startA        = 0x78
	startB        = 0x78
	stopA         = 0x0d
	stopB         = 0x0a
	protoLogin    = 0x01
	protoLocation = 0x12
)

func crc16x25(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0x8408
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}

func frame(protocol byte, serial uint16, content []byte) []byte {
	length := len(content) + 5
	out := make([]byte, 0, length+5)
	out = append(out, startA, startB, byte(length), protocol)
	out = append(out, content...)
	out = append(out, byte(serial>>8), byte(serial))
	crc := crc16x25(out[3:])
	out = append(out, byte(crc>>8), byte(crc), stopA, stopB)
	return out
}

func loginFrame(imei string, serial uint16) []byte {
	digits := "0" + imei
	content := make([]byte, 0, 9)
	for i := 0; i < 16; i += 2 {
		content = append(content, (digits[i]-'0')<<4|(digits[i+1]-'0'))
	}
	content = append(content, 0, 0, 0, 0)
	return frame(protoLogin, serial, content)
}

func positionFrame(serial uint16, lat, lon, speed, course float64, sats int, ignition bool, ts int64) []byte {
	content := make([]byte, 0, 20)
	content = append(content, byte(ts>>40), byte(ts>>32), byte(ts>>24), byte(ts>>16), byte(ts>>8), byte(ts))
	content = append(content, byte(sats))
	latRaw := uint32(int32(lat * 1e6))
	lonRaw := uint32(int32(lon * 1e6))
	content = append(content,
		byte(latRaw>>24), byte(latRaw>>16), byte(latRaw>>8), byte(latRaw),
		byte(lonRaw>>24), byte(lonRaw>>16), byte(lonRaw>>8), byte(lonRaw))
	content = append(content, byte(speed))
	content = append(content, byte(uint16(course)>>8), byte(uint16(course)))
	status := byte(0)
	if ignition {
		status |= 0x01
	}
	content = append(content, status, 0x00)
	return frame(protoLocation, serial, content)
}

type session struct {
	conn   net.Conn
	serial uint16
}

func dial(addr string, imei string) (*session, error) {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	s := &session{conn: conn, serial: 1}
	if _, err := conn.Write(loginFrame(imei, s.serial)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	ack := make([]byte, 10)
	if _, err := io.ReadFull(conn, ack); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("no ack for login: %w", err)
	}
	if ack[3] != protoLogin {
		_ = conn.Close()
		return nil, fmt.Errorf("login refused (ack protocol 0x%02x)", ack[3])
	}
	return s, nil
}

var route = [][2]float64{
	{26.4207, 50.1010}, {26.4260, 50.1060}, {26.4310, 50.1105},
	{26.4285, 50.1180}, {26.4215, 50.1205}, {26.4150, 50.1150},
	{26.4130, 50.1060}, {26.4160, 50.0995},
}

func pointAt(distKm float64) (lat, lon, course float64) {
	total := 0.0
	segs := make([]float64, len(route))
	for i := range route {
		a := route[i]
		b := route[(i+1)%len(route)]
		segs[i] = haversine(a[0], a[1], b[0], b[1])
		total += segs[i]
	}
	d := math.Mod(math.Mod(distKm, total)+total, total)
	for i := range route {
		if d <= segs[i] {
			a := route[i]
			b := route[(i+1)%len(route)]
			t := d / segs[i]
			la := a[0] + (b[0]-a[0])*t
			lo := a[1] + (b[1]-a[1])*t
			c := math.Atan2(b[1]-a[1], b[0]-a[0]) * 180 / math.Pi
			if c < 0 {
				c += 360
			}
			return la, lo, c
		}
		d -= segs[i]
	}
	return route[0][0], route[0][1], 0
}

func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	dl := (lat2 - lat1) * math.Pi / 180
	dn := (lon2 - lon1) * math.Pi / 180
	h := math.Sin(dl/2)*math.Sin(dl/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*math.Sin(dn/2)*math.Sin(dn/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(h)))
}

func main() {
	addr := flag.String("addr", "127.0.0.1:5000", "listener address")
	devicesPath := flag.String("devices", "deploy/devices.json", "same registry the listener uses")
	interval := flag.Duration("interval", 5*time.Second, "report interval per device")
	duration := flag.Duration("duration", 60*time.Second, "how long to run, 0 means forever")
	speed := flag.Float64("speed", 48, "cruise speed in km/h")
	chaos := flag.Bool("chaos", false, "drop the link occasionally to exercise the black box")
	flag.Parse()

	raw, err := os.ReadFile(*devicesPath)
	if err != nil {
		log.Fatalf("cannot read devices: %v", err)
	}
	var devices []device
	if err := json.Unmarshal(raw, &devices); err != nil {
		log.Fatalf("bad devices file: %v", err)
	}
	if len(devices) == 0 {
		log.Fatal("no devices in registry")
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	done := make(chan struct{})
	if *duration > 0 {
		go func() { time.Sleep(*duration); close(done) }()
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	totals := map[string][3]int{}

	for i, d := range devices {
		wg.Add(1)
		go func(i int, d device) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(i*7919 + 13)))
			dist := rng.Float64() * 4
			var sess *session
			var blackbox [][]byte
			sent, acked := 0, 0
			ticker := time.NewTicker(*interval)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					mu.Lock()
					totals[d.IMEI] = [3]int{sent, acked, len(blackbox)}
					mu.Unlock()
					return
				case <-stop:
					return
				case <-ticker.C:
				}
				step := *speed / 3600 * interval.Seconds()
				dist += step
				lat, lon, course := pointAt(dist)
				jitter := (rng.Float64() - 0.5) * 0.00004
				pos := positionFrame(uint16(sent+2), lat+jitter, lon+jitter,
					*speed+float64(rng.Intn(6)-3), course, 9+rng.Intn(3), true, time.Now().Unix())

				if sess == nil {
					s, err := dial(*addr, d.IMEI)
					if err != nil {
						blackbox = append(blackbox, pos)
						if len(blackbox) > 200 {
							blackbox = blackbox[1:]
						}
						time.Sleep(2 * time.Second)
						continue
					}
					sess = s
					for _, f := range blackbox {
						if _, err := sess.conn.Write(f); err != nil {
							sess = nil
							break
						}
						ack := make([]byte, 10)
						_ = sess.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
						if _, err := io.ReadFull(sess.conn, ack); err != nil {
							sess = nil
							break
						}
						acked++
					}
					if sess != nil {
						blackbox = nil
					}
				}
				if sess == nil {
					continue
				}
				if *chaos && rng.Float64() < 0.02 {
					_ = sess.conn.Close()
					sess = nil
					blackbox = append(blackbox, pos)
					continue
				}
				if _, err := sess.conn.Write(pos); err != nil {
					_ = sess.conn.Close()
					sess = nil
					blackbox = append(blackbox, pos)
					continue
				}
				sent++
				ack := make([]byte, 10)
				_ = sess.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
				if _, err := io.ReadFull(sess.conn, ack); err != nil {
					_ = sess.conn.Close()
					sess = nil
					continue
				}
				if ack[0] != startA || ack[1] != startB || ack[3] != protoLocation {
					log.Printf("%s: unexpected ack % x", d.IMEI, ack)
					continue
				}
				acked++
			}
		}(i, d)
	}

	wg.Wait()
	fmt.Println("device             sent  acked  buffered")
	for imei, t := range totals {
		fmt.Printf("%-18s %5d %6d %9d\n", imei, t[0], t[1], t[2])
	}
}
