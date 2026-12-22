# gohard impl --incremental: give the nets of the build before their
# wires back, as far as both ends are where they were (#89). nextpnr runs
# this in the same interpreter as lock_place.py, before it routes.
started = time.process_time()
arcs = whole = part = old_arcs = 0


def same(name):
    if name in kept:
        return True
    return name in pinned and name in cells and \
        ctx.cells[name].bel == cells[name][1]


for name, net in ctx.nets:
    old = nets.get(name)
    arcs += sum(1 for _ in net.users)
    if old is None or not kept or net.driver.cell is None:
        continue
    d = net.driver
    if d.cell.name != old[0] or d.port != old[1] or not same(d.cell.name):
        continue
    t = old[2].split(" ")
    before = set(zip(t[0::2], t[1::2]))
    now = [(u.cell.name, u.port) for u in net.users]
    sinks = [u for u in now if u in before and same(u[0])]
    if not sinks:
        continue
    r = old[3].split(";")
    route, found = list(zip(r[0::3], r[1::3])), len(sinks)
    if len(sinks) == len(before):
        whole += 1
    else:
        # Only the branches to the sinks that are left.
        part += 1
        up, route, seen = dict(route), [], set()
        for cell, port in sinks:
            branch = []
            wire = ctx.getBelPinWire(ctx.cells[cell].bel, port)
            while wire in up and wire not in seen:
                branch.append((wire, up[wire]))
                if not up[wire]:
                    break
                wire = ctx.getPipSrcWire(up[wire])
            else:
                if wire not in seen:
                    found -= 1
                    continue
            seen.update(w for w, _ in branch)
            route += branch
    for wire, pip in route:
        if pip:
            ctx.bindPip(pip, net, STRENGTH_STRONG)
        else:
            ctx.bindWire(wire, net, STRENGTH_STRONG)
    old_arcs += found
print("gohard: kept %d of %d arcs, %d nets whole, %d in part, %.2f s" % (
    old_arcs, arcs, whole, part, time.process_time() - started))
