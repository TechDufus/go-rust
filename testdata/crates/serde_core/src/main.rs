use serde_core::de::value::{Error, MapDeserializer, SeqDeserializer, StrDeserializer, U8Deserializer};
use serde_core::de::{self, Deserialize, Deserializer, IntoDeserializer, Visitor};
use serde_core::ser::{self, Serialize, SerializeSeq, Serializer};
use std::collections::BTreeMap;
use std::fmt;

#[derive(Debug, PartialEq)]
struct Celsius(f64);

impl<'de> Deserialize<'de> for Celsius {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        struct V;
        impl<'de> Visitor<'de> for V {
            type Value = Celsius;
            fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
                f.write_str("a temperature")
            }
            fn visit_f64<E: de::Error>(self, v: f64) -> Result<Celsius, E> {
                Ok(Celsius(v))
            }
            fn visit_u64<E: de::Error>(self, v: u64) -> Result<Celsius, E> {
                Ok(Celsius(v as f64))
            }
            fn visit_str<E: de::Error>(self, v: &str) -> Result<Celsius, E> {
                v.trim_end_matches('C').parse().map(Celsius).map_err(E::custom)
            }
        }
        d.deserialize_any(V)
    }
}

struct Csv<'a>(&'a [i32]);

struct JoinSer(String);
impl Serializer for &mut JoinSer {
    type Ok = ();
    type Error = Error;
    type SerializeSeq = Self;
    type SerializeTuple = ser::Impossible<(), Error>;
    type SerializeTupleStruct = ser::Impossible<(), Error>;
    type SerializeTupleVariant = ser::Impossible<(), Error>;
    type SerializeMap = ser::Impossible<(), Error>;
    type SerializeStruct = ser::Impossible<(), Error>;
    type SerializeStructVariant = ser::Impossible<(), Error>;
    fn serialize_i32(self, v: i32) -> Result<(), Error> {
        self.0.push_str(&v.to_string());
        Ok(())
    }
    fn serialize_seq(self, _len: Option<usize>) -> Result<Self, Error> {
        Ok(self)
    }
    fn serialize_bool(self, _: bool) -> Result<(), Error> { Err(ser::Error::custom("bool")) }
    fn serialize_i8(self, _: i8) -> Result<(), Error> { Err(ser::Error::custom("i8")) }
    fn serialize_i16(self, _: i16) -> Result<(), Error> { Err(ser::Error::custom("i16")) }
    fn serialize_i64(self, _: i64) -> Result<(), Error> { Err(ser::Error::custom("i64")) }
    fn serialize_u8(self, _: u8) -> Result<(), Error> { Err(ser::Error::custom("u8")) }
    fn serialize_u16(self, _: u16) -> Result<(), Error> { Err(ser::Error::custom("u16")) }
    fn serialize_u32(self, _: u32) -> Result<(), Error> { Err(ser::Error::custom("u32")) }
    fn serialize_u64(self, _: u64) -> Result<(), Error> { Err(ser::Error::custom("u64")) }
    fn serialize_f32(self, _: f32) -> Result<(), Error> { Err(ser::Error::custom("f32")) }
    fn serialize_f64(self, _: f64) -> Result<(), Error> { Err(ser::Error::custom("f64")) }
    fn serialize_char(self, _: char) -> Result<(), Error> { Err(ser::Error::custom("char")) }
    fn serialize_str(self, v: &str) -> Result<(), Error> {
        self.0.push_str(v);
        Ok(())
    }
    fn serialize_bytes(self, _: &[u8]) -> Result<(), Error> { Err(ser::Error::custom("bytes")) }
    fn serialize_none(self) -> Result<(), Error> { Err(ser::Error::custom("none")) }
    fn serialize_some<T: ?Sized + Serialize>(self, _: &T) -> Result<(), Error> { Err(ser::Error::custom("some")) }
    fn serialize_unit(self) -> Result<(), Error> { Err(ser::Error::custom("unit")) }
    fn serialize_unit_struct(self, _: &'static str) -> Result<(), Error> { Err(ser::Error::custom("unit struct")) }
    fn serialize_unit_variant(self, _: &'static str, _: u32, _: &'static str) -> Result<(), Error> { Err(ser::Error::custom("unit variant")) }
    fn serialize_newtype_struct<T: ?Sized + Serialize>(self, _: &'static str, _: &T) -> Result<(), Error> { Err(ser::Error::custom("newtype")) }
    fn serialize_newtype_variant<T: ?Sized + Serialize>(self, _: &'static str, _: u32, _: &'static str, _: &T) -> Result<(), Error> { Err(ser::Error::custom("newtype variant")) }
    fn serialize_tuple(self, _: usize) -> Result<Self::SerializeTuple, Error> { Err(ser::Error::custom("tuple")) }
    fn serialize_tuple_struct(self, _: &'static str, _: usize) -> Result<Self::SerializeTupleStruct, Error> { Err(ser::Error::custom("tuple struct")) }
    fn serialize_tuple_variant(self, _: &'static str, _: u32, _: &'static str, _: usize) -> Result<Self::SerializeTupleVariant, Error> { Err(ser::Error::custom("tuple variant")) }
    fn serialize_map(self, _: Option<usize>) -> Result<Self::SerializeMap, Error> { Err(ser::Error::custom("map")) }
    fn serialize_struct(self, _: &'static str, _: usize) -> Result<Self::SerializeStruct, Error> { Err(ser::Error::custom("struct")) }
    fn serialize_struct_variant(self, _: &'static str, _: u32, _: &'static str, _: usize) -> Result<Self::SerializeStructVariant, Error> { Err(ser::Error::custom("struct variant")) }
}
impl SerializeSeq for &mut JoinSer {
    type Ok = ();
    type Error = Error;
    fn serialize_element<T: ?Sized + Serialize>(&mut self, v: &T) -> Result<(), Error> {
        if !self.0.is_empty() {
            self.0.push(',');
        }
        v.serialize(&mut **self)
    }
    fn end(self) -> Result<(), Error> {
        Ok(())
    }
}
impl Serialize for Csv<'_> {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        let mut seq = s.serialize_seq(Some(self.0.len()))?;
        for x in self.0 {
            seq.serialize_element(x)?;
        }
        seq.end()
    }
}

fn main() {
    let v = Vec::<u32>::deserialize(SeqDeserializer::<_, Error>::new([1u32, 2, 3].into_iter()));
    println!("{:?}", v);
    let s = String::deserialize(StrDeserializer::<Error>::new("text"));
    println!("{:?}", s);
    let n: Result<u8, Error> = u8::deserialize(300u32.into_deserializer());
    println!("{}", n.unwrap_err());
    let n: Result<u8, Error> = u8::deserialize(200u32.into_deserializer());
    println!("{:?}", n);
    let o: Result<Option<i64>, Error> = Option::deserialize(U8Deserializer::<Error>::new(9));
    println!("{:?}", o);
    let pairs = [("a", 1i32), ("b", 2)];
    let m: Result<BTreeMap<String, i32>, Error> = BTreeMap::deserialize(MapDeserializer::new(pairs.into_iter()));
    println!("{:?}", m);
    let bad: Result<(i32, i32), Error> = <(i32, i32)>::deserialize(SeqDeserializer::<_, Error>::new([1i32].into_iter()));
    println!("{}", bad.unwrap_err());
    let c: Result<Celsius, Error> = Celsius::deserialize(21.5f64.into_deserializer());
    println!("{:?}", c);
    println!("{:?}", Celsius::deserialize(StrDeserializer::<Error>::new("30C")));
    println!("{}", Celsius::deserialize(StrDeserializer::<Error>::new("hot")).unwrap_err());
    println!("{}", Celsius::deserialize(true.into_deserializer() as de::value::BoolDeserializer<Error>).unwrap_err());
    let e: Error = de::Error::missing_field("id");
    println!("{}", e);
    let e: Error = de::Error::unknown_variant("x", &["a", "b"]);
    println!("{}", e);
    let e: Error = de::Error::invalid_length(3, &"a pair");
    println!("{}", e);

    let mut out = JoinSer(String::new());
    Csv(&[1, 2, 3]).serialize(&mut out).unwrap();
    println!("{}", out.0);
    let mut out = JoinSer(String::new());
    println!("{}", 5u64.serialize(&mut out).unwrap_err());
}
