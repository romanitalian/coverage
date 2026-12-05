package app

import "example.com/fixture/calc"

func Run() int { return calc.Double(3) }

func Never() int { return calc.Double(0) }
