[GobStruct("Point")]        // the Go type name that goes on the wire
public partial class Point  // `partial` lets the source generator build the schema
{                           // at compile time, from declaration order
    public long X { get; set; }
    public long Y { get; set; }
}
