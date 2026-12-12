package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// optionsDriver is a stub that opens with options, and says what it was asked.
type optionsDriver struct {
	stubDriver
	asked *[]OpenOptions
}

func (d optionsDriver) OpenWith(_ context.Context, _ Target, _ Secrets, o OpenOptions) (Session, error) {
	*d.asked = append(*d.asked, o)
	return nil, nil
}

// Options out of their bounds are refused before any driver is asked; the zero
// options open as Open does; others reach a driver that opens with options,
// and a driver that cannot is refused as not supported.
func TestOpenWithChecksAndRoutesTheOptions(t *testing.T) {
	ctx := context.Background()
	var asked []OpenOptions
	d := optionsDriver{stubDriver: stubDriver{}, asked: &asked}
	for _, bad := range []OpenOptions{{Connections: -1}, {Wait: -time.Second}, {MaxRow: -1}, {MaxRow: MaxRowLimit - 1}, {Databases: []string{}}} {
		if _, err := OpenWith(ctx, d, Target{}, nil, bad); !errors.Is(err, ErrOpenOptions) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	if len(asked) != 0 {
		t.Fatalf("options out of bounds reached the driver: %+v", asked)
	}
	if _, err := OpenWith(ctx, d, Target{}, nil, OpenOptions{}); CodeOf(err) != CodeNotSupported || len(asked) != 0 {
		t.Fatalf("the zero options did not open through Open: %v %+v", err, asked)
	}
	good := OpenOptions{Connections: 2, RefusePrivileged: true, MaxRow: MaxRowLimit}
	if _, err := OpenWith(ctx, d, Target{}, nil, good); err != nil || len(asked) != 1 || !reflect.DeepEqual(asked[0], good) {
		t.Fatalf("%v %+v", err, asked)
	}
	// A list of databases alone is an option too: it does not open through
	// Open.
	listed := OpenOptions{Databases: []string{"shop"}}
	if _, err := OpenWith(ctx, d, Target{}, nil, listed); err != nil || len(asked) != 2 || !reflect.DeepEqual(asked[1], listed) {
		t.Fatalf("%v %+v", err, asked)
	}
	_, err := OpenWith(ctx, stubDriver{}, Target{}, nil, good)
	var ee *Error
	if !errors.As(err, &ee) || ee.Code != CodeNotSupported || ee.Message == "" {
		t.Fatalf("a driver without options: %v", err)
	}
	if (OpenOptions{}).WaitOrDefault() != ConnectionWait || (OpenOptions{Wait: time.Second}).WaitOrDefault() != time.Second {
		t.Fatal("the wait")
	}
}
