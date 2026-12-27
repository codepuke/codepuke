[GobStruct("Point")]        // the Go type name that goes on the wire
public partial class Point  // `partial` lets the source generator build the schema,
{                           // reader and factory at compile time: no reflection
    public long X { get; set; }
    public long Y { get; set; }
}
