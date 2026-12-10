// ptr::read_volatile / write_volatile as free functions (imported and
// qualified) and pointer methods, over scalars, structs and ().
use std::ptr::{read_volatile, write_volatile};

#[derive(Debug, Clone, Copy)]
struct P {
    a: u16,
    b: (i8, char),
}

fn main() {
    let mut x = 5u64;
    unsafe {
        write_volatile(&mut x, 9);
        println!("{}", read_volatile(&x));
        std::ptr::write_volatile(&mut x as *mut u64, 11);
        let p = &mut x as *mut u64;
        p.write_volatile(p.read_volatile() + 1);
        println!("{}", std::ptr::read_volatile(p));
        let mut s = P { a: 1, b: (-2, 'q') };
        write_volatile(&mut s, P { a: 7, b: (3, 'z') });
        println!("{:?}", read_volatile(&s));
        let mut u = ();
        write_volatile(&mut u, ());
        println!("{:?}", read_volatile(&u));
    }
}
