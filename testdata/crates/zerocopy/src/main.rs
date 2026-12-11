use zerocopy::byteorder::{BigEndian, LittleEndian, U16, U32};
use zerocopy::{FromBytes, FromZeros, Immutable, IntoBytes, KnownLayout, TryFromBytes, Unaligned};

#[derive(FromBytes, IntoBytes, Immutable, KnownLayout, Debug, Clone, PartialEq)]
#[repr(C)]
struct Header {
    magic: u32,
    len: u16,
    flags: u16,
}

#[derive(FromBytes, IntoBytes, Immutable, KnownLayout, Unaligned, Debug)]
#[repr(C)]
struct Wire {
    id: U32<BigEndian>,
    port: U16<LittleEndian>,
    tag: u8,
}

#[repr(C, align(8))]
struct Al<const N: usize>([u8; N]);

fn main() {
    let h = Header { magic: 0xCAFEBABE, len: 12, flags: 0b101 };
    let bytes = h.as_bytes();
    println!("{:?}", bytes);
    println!("{:?}", Header::read_from_bytes(bytes));
    println!("{:?}", Header::read_from_bytes(&bytes[..7]).is_err());
    let r = Header::ref_from_bytes(bytes).unwrap();
    println!("{:#x} {}", r.magic, r.len);
    let pre = Al([1u8, 0, 0, 0, 2, 0, 3, 0, 9, 9, 0, 0]);
    println!("{:?}", Header::ref_from_prefix(&pre.0[..]).map(|(h, rest)| (h.clone(), rest.len())));
    let suf = Al([9u8, 9, 9, 9, 1, 0, 0, 0, 2, 0, 3, 0]);
    println!("{:?}", Header::ref_from_suffix(&suf.0[..]).map(|(rest, h)| (rest.len(), h.flags)));
    println!("{:?}", Header::ref_from_bytes(&pre.0[1..9]).is_err());

    let w = Wire::ref_from_bytes(&[0, 0, 1, 2, 0x34, 0x12, 7][..]).unwrap();
    println!("{} {} {}", w.id.get(), w.port.get(), w.tag);
    let mut raw = [0u8; 7];
    let wm = Wire::mut_from_bytes(&mut raw[..]).unwrap();
    wm.id.set(0x01020304);
    wm.port.set(0x0506);
    wm.tag = 9;
    println!("{:?}", raw);

    let z = Header::new_zeroed();
    println!("{:?} {}", z, z.as_bytes().iter().all(|b| *b == 0));
    let mut buf = [0xFFu8; 8];
    buf.zero();
    println!("{:?}", buf);
    println!("{:?}", u32::read_from_bytes(&[1, 0, 0, 0]));
    println!("{:?}", 258u16.as_bytes());
    let wd = Al([1u8, 0, 2, 0, 3, 0, 4, 0]);
    let words: &[u16] = <[u16]>::ref_from_bytes(&wd.0[..6]).unwrap();
    println!("{:?}", words);
    println!("{:?}", <[u16]>::ref_from_bytes(&wd.0[..5]).is_err());
    println!("{:?} {:?}", bool::try_read_from_bytes(&[1]), bool::try_read_from_bytes(&[2]).is_err());
    println!("{:?} {:?}", char::try_read_from_bytes(&0x41u32.to_ne_bytes()), char::try_read_from_bytes(&0xD800u32.to_ne_bytes()).is_err());
    let t: [u8; 4] = zerocopy::transmute!(0x04030201u32.to_le());
    println!("{:?}", t);
    let n: u32 = zerocopy::transmute!([1u8, 0, 0, 0]);
    println!("{}", u32::from_le(n));
    println!("{:?}", <[u8]>::ref_from_bytes_with_elems(&wd.0[..], 3));
    println!("{}", std::mem::size_of::<Header>());
}
