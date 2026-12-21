module github.com/Pi-in-Go/oh-my-pig/piglets/oh-my-pig/frontend

go 1.26.0

// PiG resolves this requirement to the version-matched staged SDK at build time.
require github.com/MichaelKinsy/PiG/extensions/sdk v0.9.0

require (
	// pig-tern's frontend package, which holds the Tern drawing and omp's look (Options.Omp).
	// The pin is the last commit on pigpen's feat/oh-my-pig branch that touches it.
	github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend v0.0.0-20261207131459-4613f950066d
	github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig v0.0.0
)

require (
	github.com/stencil-hq/tern-sdk/go/tern v0.2.1-0.20261123044329-25444b122bfb // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/term v0.46.0 // indirect
	golang.org/x/text v0.35.0 // indirect
)

// The extension lives in this repository. A staged build copies it to ./packages/oh-my-pig and
// rewrites this path (see the README).
replace github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig => ../../../components/oh-my-pig/extensions/oh-my-pig
