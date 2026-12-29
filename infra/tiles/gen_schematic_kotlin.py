#!/usr/bin/env python3
"""Regenerate mobile/mapEngine/.../tiles/JamshedpurSchematic.kt from data/jamshedpur_schematic.json."""
import json
from pathlib import Path

here = Path(__file__).resolve().parent
target = here.parents[1] / "mobile/mapEngine/src/commonMain/kotlin/tech/jamshedpur/map/tiles/JamshedpurSchematic.kt"
d = json.loads((here / "data" / "jamshedpur_schematic.json").read_text(encoding="utf-8"))
kinds={'river':'RIVER','lake':'LAKE','trunk':'TRUNK','primary':'PRIMARY','secondary':'SECONDARY','tertiary':'TERTIARY','rail':'RAIL'}
L=[]
L.append('package tech.jamshedpur.map.tiles\n')
L.append('// GENERATED from infra/tiles/data/jamshedpur_schematic.json. Do not edit by hand; edit the JSON')
L.append('// and run infra/tiles/gen_schematic_kotlin.py so the Compose backdrop and the dev tiles stay identical.')
L.append('//')
L.append('// Geometry © OpenStreetMap contributors (ODbL 1.0), simplified (Douglas-Peucker, ~30-40 m)')
L.append('// and stored as Google encoded polylines (precision 1e5, lat/lng order).\n')
L.append('/** Simplified Jamshedpur basemap drawn by [FallbackMapBackdrop]. */')
L.append('internal object JamshedpurSchematic {')
L.append('    enum class Kind { RIVER, LAKE, TRUNK, PRIMARY, SECONDARY, TERTIARY, RAIL }\n')
L.append('    class Layer(val id: String, val kind: Kind, val name: String, val polylines: List<String>)\n')
L.append('    class Place(val name: String, val lat: Double, val lng: Double)\n')
L.append('    /** Back-to-front draw order is decided by the backdrop, not by this list. */')
L.append('    val layers: List<Layer> = listOf(')
for l in d['layers']:
    L.append('        Layer(')
    L.append('            id = "%s",' % l['id'])
    L.append('            kind = Kind.%s,' % kinds[l['kind']])
    L.append('            name = "%s",' % l['name'])
    L.append('            polylines = listOf(')
    for p in l['polylines']:
        assert '"""' not in p and '$' not in p
        L.append('                """%s""",' % p)
    L.append('            ),')
    L.append('        ),')
L.append('    )\n')
L.append('    /** Label anchors (approximate locality centers). */')
L.append('    val places: List<Place> = listOf(')
for p in d['places']:
    L.append('        Place("%s", %s, %s),' % (p['name'], repr(p['lat']), repr(p['lng'])))
L.append('    )')
L.append('}')
target.write_text('\n'.join(L) + '\n', encoding='utf-8')
print(f'wrote {target}')
