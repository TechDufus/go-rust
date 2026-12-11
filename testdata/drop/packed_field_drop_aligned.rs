// Fields of a #[repr(packed)] struct are dropped from an aligned copy
// (rust#99838): a partial move, a whole drop and a Vec of packed values all
// hand Drop impls an aligned `&mut self`.
use std::hint;

struct U16(u16);
impl Drop for U16 {
    fn drop(&mut self) {
        let aligned = hint::black_box(self as *mut U16 as usize) % 2 == 0;
        println!("drop U16({}) aligned={}", self.0, aligned);
    }
}

struct HasDrop(u8);
impl Drop for HasDrop {
    fn drop(&mut self) {
        println!("drop HasDrop({})", self.0);
    }
}

struct Wrapper {
    a: U16,
    b: HasDrop,
}

#[repr(packed)]
struct Misalign(u8, Wrapper);

fn main() {
    {
        let m = Misalign(0, Wrapper { a: U16(10), b: HasDrop(1) });
        let m: ([u16; 0], Misalign) = ([], m);
        let _x = m.1 .1.b;
        println!("partial");
    }
    {
        let m = Misalign(0, Wrapper { a: U16(20), b: HasDrop(2) });
        let _m: ([u16; 0], Misalign) = ([], m);
        println!("whole");
    }
    {
        let v = vec![Misalign(1, Wrapper { a: U16(30), b: HasDrop(3) })];
        drop(v);
    }
    println!("end");
}
