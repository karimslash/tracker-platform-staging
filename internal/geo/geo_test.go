package geo

import (
	"math"
	"testing"
)

// A square around a point in Riyadh, about 1 km on a side.
var square = []Point{
	{Lat: 24.7100, Lon: 46.6700},
	{Lat: 24.7100, Lon: 46.6800},
	{Lat: 24.7200, Lon: 46.6800},
	{Lat: 24.7200, Lon: 46.6700},
}

func TestDistanceM(t *testing.T) {
	// One degree of latitude is about 111 km anywhere.
	got := DistanceM(Point{Lat: 24, Lon: 46}, Point{Lat: 25, Lon: 46})
	if math.Abs(got-111195) > 500 {
		t.Fatalf("one degree of latitude = %.0f m, want about 111195", got)
	}
	if d := DistanceM(Point{Lat: 24, Lon: 46}, Point{Lat: 24, Lon: 46}); d != 0 {
		t.Fatalf("distance to itself = %v, want 0", d)
	}
}

func TestCircleContains(t *testing.T) {
	z := Zone{Kind: "circle", Center: Point{Lat: 24.7150, Lon: 46.6750}, Radius: 500}
	if !z.Contains(Point{Lat: 24.7150, Lon: 46.6750}) {
		t.Fatal("the centre is not inside its own circle")
	}
	if !z.Contains(Point{Lat: 24.7170, Lon: 46.6750}) { // about 222 m north
		t.Fatal("a point 222 m from the centre is not inside a 500 m circle")
	}
	if z.Contains(Point{Lat: 24.7300, Lon: 46.6750}) { // about 1.7 km north
		t.Fatal("a point 1.7 km from the centre is inside a 500 m circle")
	}
}

func TestPolygonContains(t *testing.T) {
	z := Zone{Kind: "polygon", Ring: square}
	if !z.Contains(Point{Lat: 24.7150, Lon: 46.6750}) {
		t.Fatal("the middle of the square is not inside it")
	}
	if z.Contains(Point{Lat: 24.7000, Lon: 46.6750}) {
		t.Fatal("a point south of the square is inside it")
	}
	if z.Contains(Point{Lat: 24.7150, Lon: 46.6900}) {
		t.Fatal("a point east of the square is inside it")
	}
}

func TestPolygonHandlesAConcaveShape(t *testing.T) {
	// A U: the notch at the top is outside even though it sits between two arms.
	u := []Point{
		{Lat: 24.7100, Lon: 46.6700},
		{Lat: 24.7100, Lon: 46.6800},
		{Lat: 24.7200, Lon: 46.6800},
		{Lat: 24.7200, Lon: 46.6780},
		{Lat: 24.7150, Lon: 46.6780},
		{Lat: 24.7150, Lon: 46.6720},
		{Lat: 24.7200, Lon: 46.6720},
		{Lat: 24.7200, Lon: 46.6700},
	}
	z := Zone{Kind: "polygon", Ring: u}
	if !z.Contains(Point{Lat: 24.7170, Lon: 46.6710}) {
		t.Fatal("inside the left arm, reported outside")
	}
	if z.Contains(Point{Lat: 24.7170, Lon: 46.6750}) {
		t.Fatal("inside the notch, reported inside")
	}
}

func TestFewerThanThreePointsIsNeverInside(t *testing.T) {
	z := Zone{Kind: "polygon", Ring: []Point{{Lat: 24.71, Lon: 46.67}, {Lat: 24.72, Lon: 46.68}}}
	if z.Contains(Point{Lat: 24.715, Lon: 46.675}) {
		t.Fatal("a two-point ring reported a point inside")
	}
}

func TestEvaluateEntersAndLeaves(t *testing.T) {
	z := Zone{Kind: "circle", Center: Point{Lat: 24.7150, Lon: 46.6750}, Radius: 500}
	inside := Point{Lat: 24.7150, Lon: 46.6750}
	outside := Point{Lat: 24.7300, Lon: 46.6750}

	st, alert := Evaluate(z, inside, State{Inside: false})
	if !alert || !st.Inside {
		t.Fatalf("arrival not reported: state=%+v alert=%v", st, alert)
	}
	st, alert = Evaluate(z, inside, State{Inside: true})
	if alert {
		t.Fatal("a second sample inside the same zone fired an alert")
	}
	st, alert = Evaluate(z, outside, State{Inside: true})
	if !alert || st.Inside {
		t.Fatalf("departure not reported: state=%+v alert=%v", st, alert)
	}
}

// The point of the hysteresis: a vehicle sitting on the edge with GPS noise must not produce a
// stream of alerts. This walks a sample just outside the radius and back, repeatedly.
func TestEvaluateDoesNotFlapAtTheEdge(t *testing.T) {
	z := Zone{Kind: "circle", Center: Point{Lat: 24.7150, Lon: 46.6750}, Radius: 500}
	edge := Point{Lat: 24.7195, Lon: 46.6750} // about 500 m north: right on the radius
	st := State{Inside: true}
	for i := 0; i < 20; i++ {
		var alert bool
		st, alert = Evaluate(z, edge, st)
		if alert {
			t.Fatalf("alert fired on sample %d while the vehicle sat on the edge", i)
		}
	}
}

func TestPolygonDepartureNeedsTheMargin(t *testing.T) {
	z := Zone{Kind: "polygon", Ring: square}
	// Just north of the top edge, about 30 m out: inside the margin, so no departure.
	justOut := Point{Lat: 24.72027, Lon: 46.6750}
	st, alert := Evaluate(z, justOut, State{Inside: true})
	if alert || !st.Inside {
		t.Fatalf("a 30 m step off the edge fired a departure: state=%+v alert=%v", st, alert)
	}
	// A clear departure still fires.
	st, alert = Evaluate(z, Point{Lat: 24.7250, Lon: 46.6750}, st)
	if !alert || st.Inside {
		t.Fatalf("a 550 m step off the edge did not fire: state=%+v alert=%v", st, alert)
	}
}
