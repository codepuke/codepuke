// Go: type Box struct { Value any }
const PointSchema = new Schema('Point', { X: GOB_INT, Y: GOB_INT });
const BoxSchema = new Schema('Box', { Value: GOB_INTERFACE });

// An interface value travels with the name its type was registered under
// in Go, which gob.Register qualifies by package: "main.Point", not
// "Point". register() maps the schema's type to that name.
const enc = new GobEncoder();
enc.register('main.Point', PointSchema);
enc.encode(
  { Value: new GobObject('Point', { X: 3n, Y: 4n }) },
  { schema: BoxSchema },
);

// The concrete value comes back as a GobObject carrying its own field
// names, and the registered name, so it re-encodes with no registration.
const dec = new GobDecoder(enc.bytes());
const box = dec.decode<GobObject>();
const point = box.get('Value') as GobObject;

point.type;      // "Point"
point.goName;    // "main.Point"
point.get('X');  // 3n
