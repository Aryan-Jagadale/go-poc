package main

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)

var rates = map[VehicleSize]int64{Small: 1000, Medium: 2000, Large: 5000}

func bike(p string) Vehicle  { return Vehicle{Plate: p, Size: Small} }
func car(p string) Vehicle   { return Vehicle{Plate: p, Size: Medium} }
func truck(p string) Vehicle { return Vehicle{Plate: p, Size: Large} }

// small-to-large layout
func layoutAsc() []Spot {
	return []Spot{{ID: "S1", Size: Small}, {ID: "M1", Size: Medium}, {ID: "M2", Size: Medium}, {ID: "L1", Size: Large}}
}

// large-first layout: makes FirstFit and SmallestFit disagree
func layoutDesc() []Spot {
	return []Spot{{ID: "L1", Size: Large}, {ID: "M1", Size: Medium}, {ID: "S1", Size: Small}}
}

func mustPark(t *testing.T, l *ParkingLot, v Vehicle) Ticket {
	t.Helper()
	tk, err := l.Park(v, t0)
	if err != nil {
		t.Fatalf("Park(%s): unexpected error: %v", v.Plate, err)
	}
	return tk
}

// --- Allocation axis ---

func TestFirstFitFillsInLotOrder(t *testing.T) {
	l := NewParkingLot(layoutAsc(), &FirstFit{}, &HourlyPricing{Rates: rates})
	want := []string{"M1", "M2", "L1"}
	for i, w := range want {
		if got := mustPark(t, l, car("C"+string(rune('0'+i)))).SpotID; got != w {
			t.Errorf("car %d: SpotID = %s, want %s", i, got, w)
		}
	}
	if _, err := l.Park(car("C9"), t0); !errors.Is(err, ErrLotFull) {
		t.Errorf("4th car: err = %v, want ErrLotFull", err)
	}
	if got := mustPark(t, l, bike("B1")).SpotID; got != "S1" {
		t.Errorf("bike: SpotID = %s, want S1", got)
	}
}

func TestFirstFitTakesBigSpotForBike(t *testing.T) {
	l := NewParkingLot(layoutDesc(), &FirstFit{}, &HourlyPricing{Rates: rates})
	if got := mustPark(t, l, bike("B1")).SpotID; got != "L1" {
		t.Errorf("FirstFit bike: SpotID = %s, want L1", got)
	}
}

func TestSmallestFitSavesBigSpots(t *testing.T) {
	l := NewParkingLot(layoutDesc(), &SmallestFit{}, &HourlyPricing{Rates: rates})
	if got := mustPark(t, l, bike("B1")).SpotID; got != "S1" {
		t.Errorf("bike: SpotID = %s, want S1", got)
	}
	if got := mustPark(t, l, car("C1")).SpotID; got != "M1" {
		t.Errorf("car: SpotID = %s, want M1", got)
	}
	if got := mustPark(t, l, car("C2")).SpotID; got != "L1" {
		t.Errorf("2nd car: SpotID = %s, want L1", got)
	}
}

func TestNoSpotBigEnough(t *testing.T) {
	l := NewParkingLot([]Spot{{ID: "S1", Size: Small}, {ID: "S2", Size: Small}}, &FirstFit{}, &HourlyPricing{Rates: rates})
	if _, err := l.Park(truck("T1"), t0); !errors.Is(err, ErrLotFull) {
		t.Errorf("truck in bike-only lot: err = %v, want ErrLotFull", err)
	}
	if l.FreeSpots() != 2 {
		t.Errorf("FreeSpots = %d, want 2", l.FreeSpots())
	}
}

// --- Pricing axis (through the lot) ---

func TestHourlyPricing(t *testing.T) {
	cases := []struct {
		name string
		v    Vehicle
		stay time.Duration
		want int64
	}{
		{"car 0m (min 1h)", car("A"), 0, 2000},
		{"car 30m", car("B"), 30 * time.Minute, 2000},
		{"car 60m", car("C"), 60 * time.Minute, 2000},
		{"car 61m", car("D"), 61 * time.Minute, 4000},
		{"truck 3h", truck("E"), 3 * time.Hour, 15000},
		{"bike 2h30m", bike("F"), 150 * time.Minute, 3000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := NewParkingLot(layoutAsc(), &FirstFit{}, &HourlyPricing{Rates: rates})
			tk := mustPark(t, l, c.v)
			fee, err := l.Unpark(tk.ID, t0.Add(c.stay))
			if err != nil {
				t.Fatalf("Unpark: %v", err)
			}
			if fee != c.want {
				t.Errorf("fee = %d, want %d", fee, c.want)
			}
		})
	}
}

// --- Lot lifecycle ---

func TestUnparkFreesSpotAndRejectsReuse(t *testing.T) {
	l := NewParkingLot(layoutAsc(), &FirstFit{}, &HourlyPricing{Rates: rates})
	tk := mustPark(t, l, car("C1"))
	if l.FreeSpots() != 3 {
		t.Fatalf("after park: FreeSpots = %d, want 3", l.FreeSpots())
	}
	if _, err := l.Unpark(tk.ID, t0.Add(time.Hour)); err != nil {
		t.Fatalf("Unpark: %v", err)
	}
	if l.FreeSpots() != 4 {
		t.Errorf("after unpark: FreeSpots = %d, want 4", l.FreeSpots())
	}
	if _, err := l.Unpark(tk.ID, t0.Add(2*time.Hour)); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("second Unpark: err = %v, want ErrTicketNotFound", err)
	}
	if _, err := l.Unpark("nope", t0); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("unknown ticket: err = %v, want ErrTicketNotFound", err)
	}
	// freed spot is reusable
	if got := mustPark(t, l, car("C2")).SpotID; got != "M1" {
		t.Errorf("re-park: SpotID = %s, want M1", got)
	}
}

func TestTicketIDsUnique(t *testing.T) {
	l := NewParkingLot(layoutAsc(), &FirstFit{}, &HourlyPricing{Rates: rates})
	a := mustPark(t, l, bike("B1"))
	b := mustPark(t, l, car("C1"))
	if a.ID == "" || a.ID == b.ID {
		t.Errorf("ticket IDs must be non-empty and unique: %q, %q", a.ID, b.ID)
	}
}

// --- Encapsulation ---

func TestCallerSliceDoesNotLeakIntoLot(t *testing.T) {
	spots := layoutAsc()
	l := NewParkingLot(spots, &FirstFit{}, &HourlyPricing{Rates: rates})
	spots[1].ID = "HACKED"
	spots[1].Size = Small
	if got := mustPark(t, l, car("C1")).SpotID; got != "M1" {
		t.Errorf("SpotID = %s, want M1 (lot must copy the caller's spots)", got)
	}
}

// --- Part B: new pricing rule, zero changes to allocation or lot ---
// Uncomment once you've added FirstHourFreePricing.
//
// FirstHourFreePricing: first started hour free, then Rates[size] per started hour.
// 30m -> 0, 60m -> 0, 61m -> 1h charged, 3h -> 2h charged.
//
func TestFirstHourFreePricing(t *testing.T) {
	cases := []struct {
		stay time.Duration
		want int64
	}{
		{30 * time.Minute, 0},
		{60 * time.Minute, 0},
		{61 * time.Minute, 2000},
		{3 * time.Hour, 4000},
	}
	for _, c := range cases {
		l := NewParkingLot(layoutAsc(), &FirstFit{}, &FirstHourFreePricing{Rates: rates})
		tk := mustPark(t, l, car("C1"))
		fee, err := l.Unpark(tk.ID, t0.Add(c.stay))
		if err != nil {
			t.Fatalf("Unpark: %v", err)
		}
		if fee != c.want {
			t.Errorf("stay %v: fee = %d, want %d", c.stay, fee, c.want)
		}
	}
}
