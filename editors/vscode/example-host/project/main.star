"""A garden of the example host."""

load("@garden//kinds", "PlantKind")
load("//beds/util.star", "names")

favourite: PlantKind = "basil"

beds = [
    plant("t1", "tomato"),
    plant("b1", favourite),
]

labels = names(beds)
