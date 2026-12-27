package hifi

import "github.com/jmbrittain25/in-cluster-viz/internal/feed"

// Shot is what the imagery system tells the classifier about an image that it
// took: the description, and what is really in it. The classifier turns this into
// what an algorithm would have found.
type Shot struct {
	Image   feed.Image // Available is when the raw image is delivered
	Key     string     // of the image, relative to the input prefix
	Objects []Object
	// Clutter are things in the image that could be taken for an object, such as
	// containers, sheds and rocks: false alarms gather there.
	Clutter []Object
	// Lon and Lat of a pixel, by the true geometry, without the shift that
	// Image.GeoSigma describes.
	ToGround func(px, py float64) (lon, lat float64)
	// Shift is that error of the image, east and north in metres. Positions read
	// from the image have it.
	Shift [2]float64
}

// Object is one true thing in an image.
type Object struct {
	Entity  string // empty for clutter
	Class   string // class ID; for clutter, the kind of shape
	X, Y    float64
	Heading float64 // degrees, of the long axis in the world, clockwise from north
	Length  float64 // metres
	Width   float64
	// Visible is the share not hidden by cloud, shadow or the edge, 0 to 1.
	Visible float64
	// Contrast to what lies around it, in units of the noise there.
	Contrast float64
	Moving   float64 // m/s; moving objects are smeared or displaced in SAR
	Lon, Lat float64 // true
	Alt      float64
}
