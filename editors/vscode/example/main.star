"""An example garden."""

load("//garden/util.star", "names", "total_spacing")

beds = [
    plant("t1", kind = "tomato", season = "summer"),
    plant("b1", kind = "basil", spacing = 20),
]

width = total_spacing(beds)
labels = names(beds)
first = beds[0].get("name")
north = bed("north")
rows = north.rows
