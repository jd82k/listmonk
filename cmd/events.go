package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
)

// eventKeepAlive is how often EventStream writes something when there are no events.
var eventKeepAlive = 30 * time.Second

// EventStream serves an endpoint that never closes and pushes a
// live event stream (text/event-stream) such as a error messages.
func (a *App) EventStream(c *echo.Context) error {
	hdr := c.Response().Header()
	hdr.Set(echo.HeaderContentType, "text/event-stream")
	hdr.Set(echo.HeaderCacheControl, "no-store")
	hdr.Set(echo.HeaderConnection, "keep-alive")
	// A proxy such as Nginx must pass each event on, not hold it.
	hdr.Set("X-Accel-Buffering", "no")

	// Subscribe to the event stream with a random ID.
	id := fmt.Sprintf("api:%v", time.Now().UnixNano())
	sub, err := a.events.Subscribe(id)
	if err != nil {
		log.Fatalf("error subscribing to events: %v", err)
	}

	// Answer at once and then now and then: a proxy in front ends a request that sends nothing
	// for a while (Nginx after 60 seconds, with 504), and the browser does not open the stream
	// again after that.
	rc := http.NewResponseController(c.Response())
	c.Response().WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		a.events.Unsubscribe(id)
		return err
	}
	keepAlive := time.NewTicker(eventKeepAlive)
	defer keepAlive.Stop()

	ctx := c.Request().Context()
	for {
		select {
		case <-keepAlive.C:
			// A line starting with a colon is a comment: the browser leaves it out.
			c.Response().Write([]byte(": keep-alive\n\n"))
			if err := rc.Flush(); err != nil {
				a.events.Unsubscribe(id)
				return err
			}

		case e := <-sub:
			b, err := json.Marshal(e)
			if err != nil {
				a.log.Printf("error marshalling event: %v", err)
				continue
			}

			c.Response().Write([]byte(fmt.Sprintf("retry: 3000\ndata: %s\n\n", b)))
			if err := rc.Flush(); err != nil {
				a.events.Unsubscribe(id)
				return err
			}

		case <-ctx.Done():
			// On HTTP connection close, unsubscribe.
			a.events.Unsubscribe(id)
			return nil
		}
	}

}
