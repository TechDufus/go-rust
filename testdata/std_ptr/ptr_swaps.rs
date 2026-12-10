// ptr::swap_nonoverlapping over element ranges, ptr::swap through raw
// pointers (Copy tuples and owned Strings), and the raw-pointer copy_to /
// copy_from methods (overlapping and _nonoverlapping).
mod swaps {
    use std::ptr;

    pub fn run() {
        let mut a = [1u64, 2, 3, 4];
        let mut b = [9u64, 8, 7, 6];
        unsafe {
            ptr::swap_nonoverlapping(a.as_mut_ptr(), b.as_mut_ptr().add(1), 2);
        }
        println!("{:?} {:?}", a, b);
        let mut x = (1u8, 'x');
        let mut y = (2u8, 'y');
        unsafe { ptr::swap(&mut x, &mut y) };
        println!("{:?} {:?}", x, y);
        let mut v = vec![String::from("a"), String::from("b")];
        let p = v.as_mut_ptr();
        unsafe { ptr::swap(p, p.add(1)) };
        println!("{:?}", v);
    }
}

mod copy_methods {
    pub fn run() {
        let mut a = [1u16, 2, 3, 4, 5];
        let p = a.as_mut_ptr();
        unsafe {
            p.copy_to(p.add(1), 3);
        }
        println!("{:?}", a);
        let src = [9u16, 8];
        let mut b = [0u16; 4];
        unsafe {
            b.as_mut_ptr().add(2).copy_from_nonoverlapping(src.as_ptr(), 2);
            src.as_ptr().copy_to_nonoverlapping(b.as_mut_ptr(), 1);
        }
        println!("{:?}", b);
        let mut c = [1u8, 2, 3, 4];
        let q = c.as_mut_ptr();
        unsafe { q.copy_from(q.add(2), 2) };
        println!("{:?}", c);
    }
}

fn main() {
    swaps::run();
    copy_methods::run();
}
