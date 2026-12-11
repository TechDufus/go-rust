use zerocopy::{FromBytes, FromZeros, Immutable, IntoBytes, KnownLayout, TryFromBytes, Unaligned};

#[derive(Debug, Clone, Copy, PartialEq, FromBytes, IntoBytes, Immutable, KnownLayout, Unaligned)]
#[repr(C, packed)]
struct Packed {
    a: u8,
    b: [u8; 3],
    c: u8,
}

#[derive(Debug, PartialEq, Eq, Clone, Copy, TryFromBytes, IntoBytes, Immutable, KnownLayout)]
#[repr(u8)]
enum Kind {
    Idle = 0,
    Run = 1,
    Stop = 7,
}

#[derive(Debug, FromZeros, IntoBytes, Immutable, KnownLayout, PartialEq)]
#[repr(C)]
struct Slots {
    ids: [u16; 4],
    flag: u32,
}

#[derive(Debug, KnownLayout, FromBytes, Immutable, IntoBytes)]
#[repr(C)]
struct Prefixed<T: ?Sized> {
    count: u8,
    pad: [u8; 1],
    tail: T,
}

#[derive(Debug, TryFromBytes, KnownLayout, Immutable)]
#[repr(C)]
struct Record {
    kind: Kind,
    on: bool,
    pad: [u8; 2],
}

#[derive(FromBytes, IntoBytes, Immutable, KnownLayout, Debug)]
#[repr(transparent)]
struct Meters(u32);

#[repr(C, align(8))]
struct Al<const N: usize>([u8; N]);

fn main() {
    let p = Packed { a: 1, b: [2, 3, 4], c: 5 };
    println!("{:?} {}", p.as_bytes(), std::mem::size_of::<Packed>());
    println!("{:?}", Packed::ref_from_bytes(&[9u8, 8, 7, 6, 5][..]).map(|p| (p.a, p.b, p.c)));
    println!("{:?}", Packed::read_from_bytes(&[1u8; 5]).unwrap() == Packed { a: 1, b: [1; 3], c: 1 });

    for b in [0u8, 1, 2, 7] {
        println!("{} -> {:?}", b, Kind::try_read_from_bytes(&[b]));
    }
    println!("{:?}", Kind::Stop.as_bytes());

    let s = Slots::new_zeroed();
    println!("{:?} {:?}", s, s.as_bytes().len());
    let mut s2 = Slots::new_zeroed();
    s2.ids[2] = 513;
    s2.flag = 1;
    println!("{:?}", s2.as_bytes());

    let data = [3u8, 0, 10, 20, 30];
    let pr = Prefixed::<[u8]>::ref_from_bytes(&data[..]).unwrap();
    println!("{} {:?} {}", pr.count, &pr.tail, pr.tail.len());
    let al = Al([1u8, 0, 5, 0, 6, 0, 0, 0]);
    let pr2 = Prefixed::<[u16]>::ref_from_bytes_with_elems(&al.0[..6], 2).unwrap();
    println!("{} {:?}", pr2.count, &pr2.tail);

    println!("{:?}", Record::try_ref_from_bytes(&[1u8, 1, 0, 0][..]));
    println!("{:?}", Record::try_ref_from_bytes(&[2u8, 1, 0, 0][..]).is_err());
    println!("{:?}", Record::try_ref_from_bytes(&[1u8, 5, 0, 0][..]).is_err());
    println!("{:?} {:?}", Meters(100).as_bytes(), Meters::read_from_bytes(&[1, 1, 0, 0]));
    println!("{} {}", std::mem::align_of::<Slots>(), std::mem::size_of::<Slots>());
}
