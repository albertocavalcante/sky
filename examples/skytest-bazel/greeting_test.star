"""Run from this directory: skytest -stubs bazel_stubs.star ."""

load(":greeting.bzl", "GreetingInfo", "make_greeting")

def test_names_are_sorted():
    info = make_greeting(["Bo", "Al"])
    assert.eq(info, GreetingInfo(names = ["Al", "Bo"], text = "Hi, Al and Bo!"))

def test_polite():
    assert.eq(make_greeting(["Al"], polite = True).text, "Good day, Al!")

def test_no_names():
    assert.fails(lambda: make_greeting([]), "must not be empty")
