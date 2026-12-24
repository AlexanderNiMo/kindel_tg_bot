package main

import "flag"

func main() {
	path := flag.String("config", "config.yaml", "path to YAML configuration")
	flag.Parse()

	newApp(*path).Run()
}
