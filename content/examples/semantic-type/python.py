# Go: type Status string
class Status(enum.Enum):
    UNSET = ""   # Go's zero value, which the encoder omits
    ACTIVE = "active"
    INACTIVE = "inactive"

GOB_STATUS = SemanticType(
    wire_type=GOB_STRING,
    encode=lambda status: status.value,   # Status → str for the wire
    decode=Status,                        # str → Status, when you call it
    zero=Status.UNSET,
)

UserSchema = Schema("User", Name=GOB_STRING, Status=GOB_STATUS)

data = pygob.encode({"Name": "Ada", "Status": Status.ACTIVE}, schema=UserSchema)

# Nothing on the wire marks the field as a Status, so it decodes back as
# the underlying primitive; GOB_STATUS.decode converts it.
user = pygob.decode(data)
print(user.Status)                      # "active"
print(GOB_STATUS.decode(user.Status))   # Status.ACTIVE
