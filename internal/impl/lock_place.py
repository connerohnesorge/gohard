# gohard impl --incremental: put the cells of the build before back where
# they were. nextpnr runs this before it places the others (#89).
# DATA (see incremental.go) and LIMIT are set in front of this text.
import time

started = time.process_time()
cells, links, nets = {}, {}, {}
with open(DATA) as f:
    for line in f.read().split("\n"):
        t = line.split("\t")
        if t[0] == "c":
            cells[t[1]] = (t[2], t[3])
        elif t[0] == "l":
            links[(t[1], t[2])] = (t[3], t[4])
        elif t[0] == "n":
            nets[t[1]] = t[2:]

# A cell is as before when its name and its type are. Cells joined by
# LINKS have to stay together (a carry chain), so they go back all or
# none, and only if they are joined as before.
new, pinned, total = {}, set(), 0
for name, cell in ctx.cells:
    total += 1
    if cell.bel is not None or any(k == "BEL" for k, _ in cell.attrs):
        pinned.add(name)
    elif cells.get(name, ("", ""))[0] == cell.type:
        new[name] = cell
group = {}


def root(name):
    while group.get(name, name) != name:
        name = group[name]
    return name


broken = set()
for _, net in ctx.nets:
    d = net.driver
    if d.cell is None or d.port not in LINKS:
        continue
    for u in net.users:
        if u.port not in LINKS[d.port]:
            continue
        a, b = d.cell.name, u.cell.name
        if a in pinned or b in pinned:
            continue
        group[root(b)] = root(a)
        if links.get((b, u.port)) != (a, d.port):
            broken.add(a)
        if a not in new:
            broken.add(b)
        if b not in new:
            broken.add(a)
# Between fixed cells a new one can end up far from what it is wired to.
# The cells next to it on a small net move with it: on the designs of
# tools/implbench this turns a loss of 9 to 12 % fmax into less than 5 %.
for _, net in ctx.nets:
    if net.driver.cell is None:
        continue
    pins = [net.driver.cell.name] + [u.cell.name for u in net.users]
    if len(pins) <= 3 and any(
            p not in new and p not in pinned for p in pins):
        broken.update(p for p in pins if p not in pinned)
broken = {root(n) for n in broken}
locked = {}
for name, cell in new.items():
    if root(name) not in broken:
        locked[name] = cells[name][1]

kept = {}
if len(locked) + len(pinned) < total * (1 - LIMIT):
    locked = {}
else:
    for name, bel in locked.items():
        if ctx.checkBelAvail(bel):
            ctx.bindBel(bel, new[name], STRENGTH_USER)
            kept[name] = bel
    # Cells that share a tile share its clock and enable too: what does
    # not fit there any more goes, with the cells it is joined to.
    out = {root(n) for n in locked if n not in kept}
    out |= {root(n) for n, bel in kept.items()
            if not ctx.isBelLocationValid(bel, False)}
    for name in [n for n in kept if root(n) in out]:
        ctx.unbindBel(kept.pop(name))
print("gohard: kept %d of %d cells, %d pinned, %.2f s" % (
    len(kept), total, len(pinned), time.process_time() - started))
