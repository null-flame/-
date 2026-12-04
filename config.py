"""Sensitive configuration: accounts, passwords, monitor user.

⚠️  DO NOT COMMIT THIS FILE — it is listed in .gitignore.
    Keep a safe backup outside the repo.
"""
from enum import IntEnum


class Rank(IntEnum):
    Shadow = 1; Phantom = 2; Spectre = 3; Wraith = 4
    Revenat = 5; ECLIPSE = 6; VOID_LORD = 7; GHOST_PRIME = 8


ACCOUNTS = {
    "no.python": {"password":"Gh0st#9x7","rank":Rank.GHOST_PRIME,"team":"RED","admin":True,"display":"no.python"},
    "amir":      {"password":"amir1010","rank":Rank.GHOST_PRIME,"team":"BLUE","admin":True},
    "ez":        {"password":"ezez9010","rank":Rank.GHOST_PRIME,"team":"YELLOW","admin":True},
    "taha":      {"password":"grtaha1020","rank":Rank.GHOST_PRIME,"team":"GRAY","admin":True},
    "vexor":     {"password":"green10pez","rank":Rank.GHOST_PRIME,"team":"GREEN","admin":True},
    "kjp":       {"password":"kjpkjp1010","rank":Rank.Phantom,"team":"GRAY","admin":False},
    "mahan":     {"password":"mahan1050","rank":Rank.Phantom,"team":"YELLOW","admin":False},
    "master":    {"password":"master104080","rank":Rank.Phantom,"team":"GREEN","admin":False},
}

MONITOR_USER = "no.python"