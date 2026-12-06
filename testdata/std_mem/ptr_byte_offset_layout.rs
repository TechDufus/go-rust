use std::mem::{self, ManuallyDrop, MaybeUninit};
use std::ptr::{self, addr_of};
use std::time::Duration;

#[repr(C)]
struct Triple {
    a: u32,
    b: u32,
    c: u32,
}

#[repr(C, packed(2))]
struct Packed<T: ?Sized>(u8, ManuallyDrop<T>);

#[repr(C, u8)]
#[derive(Copy, Clone, Debug, PartialEq)]
enum Tagged {
    A(u32),
    B { x: u8, y: i16, z: u8 },
    C(Duration),
}

#[repr(u8)]
#[derive(Copy, Clone)]
enum Tag {
    A,
    B,
    C,
}

#[repr(C)]
#[derive(Copy, Clone)]
struct VarA(u32);

#[repr(C)]
#[derive(Copy, Clone)]
struct VarB {
    x: u8,
    y: i16,
    z: u8,
}

#[repr(C)]
#[derive(Copy, Clone)]
struct VarC(Duration);

#[repr(C)]
union Payload {
    a: VarA,
    b: VarB,
    c: VarC,
}

#[repr(C)]
struct TaggedRepr {
    tag: Tag,
    payload: Payload,
}

fn main() {
    unsafe {
        // Struct field offsets and wrapping pointer arithmetic.
        let s = Triple { a: 1, b: 2, c: 3 };
        let pa = &s.a as *const u32;
        let pc = &s.c as *const u32;
        let off = pc.offset_from(pa);
        let uoff = pc.offset_from_unsigned(pa);
        let p_null = ptr::null::<u32>().wrapping_offset(1);
        let p_four = 4 as *const u32;
        println!("{} {} {}", off, uoff, p_null.offset_from(p_four));

        // Packed struct with dyn tail: size, align, and field offset preserved.
        let pk = Packed(0, ManuallyDrop::new(7usize));
        let ps: &Packed<usize> = &pk;
        let pu: &Packed<dyn Send> = ps;
        let o1 = addr_of!(ps.1).cast::<u8>().offset_from(addr_of!(ps.0));
        let o2 = addr_of!(pu.1).cast::<u8>().offset_from(addr_of!(pu.0));
        println!(
            "{} {} {}",
            mem::size_of_val(ps) == mem::size_of_val(pu),
            mem::align_of_val(ps) == mem::align_of_val(pu),
            o1 == o2 && o1 == 2
        );

        // Byte-by-byte pointer memcpy.
        let src_ptr = &99i32;
        let mut dst_ptr = ptr::null::<i32>();
        let d = &mut dst_ptr as *mut _ as *mut MaybeUninit<u8>;
        let r = &src_ptr as *const _ as *const MaybeUninit<u8>;
        for i in 0..mem::size_of::<&i32>() {
            *d.add(i) = *r.add(i);
        }
        println!("{}", *dst_ptr);

        // size_of_val_raw on huge null raw slice.
        let big = mem::size_of_val_raw(ptr::slice_from_raw_parts(0 as *const u8, 123456));
        println!("{}", big);

        // Mutable transmute view of #[repr(C, u8)] enum.
        let mut val: Tagged = mem::zeroed();
        {
            let v: &mut TaggedRepr = mem::transmute(&mut val);
            v.tag = Tag::B;
            v.payload.b = VarB { x: 5, y: -12, z: 9 };
        }
        println!("{:?}", val);
        {
            let v: &mut TaggedRepr = mem::transmute(&mut val);
            v.tag = Tag::C;
            v.payload.c = VarC(Duration::new(42, 7));
        }
        println!("{:?}", val);
    }
}
