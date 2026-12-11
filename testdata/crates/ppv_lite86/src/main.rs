use ppv_lite86::{dispatch_light128, ArithOps, Machine, MultiLane, RotateEachWord32, StoreBytes, Vec4, Words4};

dispatch_light128!(m, Mach, {
    fn mix(input: [u32; 4]) -> [u32; 4] {
        let a: <Mach as Machine>::u32x4 = m.vec(input);
        let b = a + a;
        let c = (a ^ b).rotate_each_word_right16();
        c.to_lanes()
    }
});

dispatch_light128!(m, Mach, {
    fn shuffles(input: [u32; 4]) -> ([u32; 4], [u32; 4], [u32; 4]) {
        let a: <Mach as Machine>::u32x4 = m.vec(input);
        (a.shuffle1230().to_lanes(), a.shuffle2301().to_lanes(), a.shuffle3012().to_lanes())
    }
});

dispatch_light128!(m, Mach, {
    fn lanes_bytes(bytes: &[u8]) -> ([u32; 4], Vec<u8>) {
        let v: <Mach as Machine>::u32x4 = m.read_le(bytes);
        let mut out = vec![0u8; 16];
        v.write_be(&mut out);
        (v.to_lanes(), out)
    }
});

dispatch_light128!(m, Mach, {
    fn extract_insert(input: [u32; 4]) -> (u32, [u32; 4]) {
        let a: <Mach as Machine>::u32x4 = m.vec(input);
        let b = a.insert(0xdead_beef, 2);
        (b.extract(2) + a.extract(0), b.to_lanes())
    }
});

dispatch_light128!(m, Mach, {
    fn wide(input: [u32; 4]) -> [[u32; 4]; 2] {
        let a: <Mach as Machine>::u32x4 = m.vec(input);
        let w: <Mach as Machine>::u32x4x2 = m.vec([a, a + a]);
        let w = w + w;
        w.to_lanes().map(|l| l.to_lanes())
    }
});

fn main() {
    println!("{:x?}", mix([1, 2, 3, 0xffff_ffff]));
    let (x, y, z) = shuffles([10, 20, 30, 40]);
    println!("{:?} {:?} {:?}", x, y, z);
    let bytes: Vec<u8> = (0..16).collect();
    let (words, be) = lanes_bytes(&bytes);
    println!("{:x?} {:?}", words, be);
    println!("{:x?}", extract_insert([1, 2, 3, 4]));
    println!("{:?}", wide([1, 2, 3, 4]));
    fn is_arith<T: ArithOps>() {}
    let _ = is_arith::<<ppv_lite86::x86_64::SSE2 as Machine>::u32x4>;
    println!("ok");
}
