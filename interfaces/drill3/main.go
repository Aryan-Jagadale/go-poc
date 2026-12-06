package main

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	ErrLotFull        = errors.New("no fitting spot available")
	ErrTicketNotFound = errors.New("ticket not found")
	ErrAlreadyParked  = errors.New("vehicle already parked")
)

// --- Domain ---

type VehicleSize int

const (
	Small  VehicleSize = iota // bike
	Medium                    // car
	Large                     // truck
)

type Vehicle struct {
	Plate string
	Size  VehicleSize
}

// Spot fits a vehicle when spot.Size >= vehicle.Size.
// You may add unexported fields (e.g. occupancy).
type Spot struct {
	ID       string
	Size     VehicleSize
	occupied bool
}

// Ticket is the receipt handed to the driver on entry.
type Ticket struct {
	ID        string
	Plate     string
	SpotID    string
	EntryTime time.Time
}

// --- Axis 1: WHICH spot a vehicle gets ---

// SpotAllocationStrategy decides which free spot a vehicle gets.
// TODO: design the method(s). What does the strategy need to see,
// and what should it hand back?
type SpotAllocationStrategy interface {
	Allocate(spots []*Spot, v VehicleSize) *Spot
}

// FirstFit: the first free spot (in lot order) that fits the vehicle.
type FirstFit struct{}

// TODO: implement SpotAllocationStrategy for FirstFit.
func (f *FirstFit) Allocate(spots []*Spot, v VehicleSize) *Spot {
	for _, spot := range spots {
		if spot != nil && spot.Size >= v && !spot.occupied {
			return spot
		}
	}
	return nil
}

// SmallestFit: the free spot with the smallest size that still fits.
// Ties go to the earlier spot in lot order. Saves big spots for big vehicles.
type SmallestFit struct{}

// TODO: implement SpotAllocationStrategy for SmallestFit.
func (s *SmallestFit) Allocate(spots []*Spot, v VehicleSize) *Spot {
	var best *Spot
	for _, spot := range spots {
		if spot == nil || spot.Size < v || spot.occupied {
			continue
		}
		if best == nil || spot.Size < best.Size {
			best = spot
		}
	}
	return best
}

// --- Axis 2: HOW MUCH a stay costs ---

// PricingStrategy decides the fee for a stay.
// TODO: design the method(s). What does pricing need to know?
type PricingStrategy interface {
	Price(v VehicleSize, stay time.Duration) int64
}

// HourlyPricing: Rates[size] per started hour (paise). Minimum charge 1 hour.
// 30m -> 1h, 60m -> 1h, 61m -> 2h.
type HourlyPricing struct {
	Rates map[VehicleSize]int64
}

// TODO: implement PricingStrategy for HourlyPricing.
func (h *HourlyPricing) Price(v VehicleSize, stay time.Duration) int64 {
	hours := int64(stay.Hours())
	if stay.Minutes() > float64(hours*60) {
		hours++
	}
	if hours < 1 {
		hours = 1
	}
	return hours * h.Rates[v]
}
//FirstHourFreePricing: First hour is free, then rates[size] per started hour (paise).
type FirstHourFreePricing struct {
	Rates map[VehicleSize]int64
}

func (h *FirstHourFreePricing) Price(v VehicleSize, stay time.Duration) int64 {
	hours := int64(stay.Hours())
	if stay.Minutes() > float64(hours*60) {
		hours++
	}
	if hours < 1 {
		hours = 1
	}
	return (hours - 1) * h.Rates[v]
}

// --- The lot ---

// parkedCar is one notebook page: what Unpark needs to know about a ticket.
type parkedCar struct {
	spot      *Spot
	plate     string
	size      VehicleSize
	entryTime time.Time
}

type ParkingLot struct {
	spot            []*Spot
	alloc           SpotAllocationStrategy
	pricing         PricingStrategy
	reservedTickets map[string]parkedCar // ticket ID -> page
	plateToTicket   map[string]string    // plate -> ticket ID, cars inside right now
	nextID          int
	mu              sync.Mutex
}

// NewParkingLot builds a lot from the given spot layout (in lot order).
// Changing the caller's slice afterwards must not affect the lot.
func NewParkingLot(spots []Spot, alloc SpotAllocationStrategy, pricing PricingStrategy) *ParkingLot {
	own := make([]Spot, len(spots))
	copy(own, spots)

	spotsCopy := make([]*Spot, len(own))
	for i := 0; i < len(own); i++ {
		spotsCopy[i] = &own[i]
	}

	return &ParkingLot{
		spot:            spotsCopy,
		alloc:           alloc,
		pricing:         pricing,
		reservedTickets: make(map[string]parkedCar),
		plateToTicket:   make(map[string]string),
	}
}

// Park assigns a spot using the allocation strategy and issues a ticket.
// Returns ErrAlreadyParked if the plate is already inside,
// and ErrLotFull when no free spot fits.
func (l *ParkingLot) Park(v Vehicle, at time.Time) (Ticket, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, inside := l.plateToTicket[v.Plate]; inside {
		return Ticket{}, fmt.Errorf("plate %s: %w", v.Plate, ErrAlreadyParked)
	}

	spot := l.alloc.Allocate(l.spot, v.Size)
	if spot == nil {
		return Ticket{}, ErrLotFull
	}

	l.nextID++
	ticketID := fmt.Sprintf("T%d", l.nextID)

	spot.occupied = true
	l.reservedTickets[ticketID] = parkedCar{
		spot:      spot,
		plate:     v.Plate,
		size:      v.Size,
		entryTime: at,
	}
	l.plateToTicket[v.Plate] = ticketID

	ticket := Ticket{
		ID:        ticketID,
		Plate:     v.Plate,
		SpotID:    spot.ID,
		EntryTime: at,
	}
	return ticket, nil
}

// Unpark frees the spot and returns the fee from the pricing strategy.
// Returns ErrTicketNotFound for unknown or already-used tickets.
func (l *ParkingLot) Unpark(ticketID string, at time.Time) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	//Check if the ticket exists
	page, exists := l.reservedTickets[ticketID]
	if !exists {
		return 0, ErrTicketNotFound
	}
	//calculate the duration of the stay
	duration := at.Sub(page.entryTime)
	fee := l.pricing.Price(page.size,duration)

	delete(l.reservedTickets, ticketID)
	delete(l.plateToTicket, page.plate)

	page.spot.occupied = false

	return fee, nil
}

// FreeSpots returns how many spots are currently unoccupied.
func (l *ParkingLot) FreeSpots() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	count := 0
	for _, spot := range l.spot {
		if !spot.occupied {
			count++
		}
	}
	return count
}

func main() {
	fmt.Println("Drill 3: Strategy on two axes")
}
