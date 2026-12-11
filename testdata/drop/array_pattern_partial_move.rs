// `let [x, _, z] = arr;` moves only the bound elements: the rest stay owned by
// `arr` and drop at its scope end, after the bindings; a pattern binding every
// element moves the whole array; `Vec::retain` drops what it removes.
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    {
        let arr = [N("a0"), N("a1"), N("a2")];
        let [x, _, z] = arr;
        println!("x {} z {}", x.0, z.0);
    }
    println!("--");
    {
        let all = [N("b0"), N("b1")];
        let [p, q] = all;
        println!("{} {}", q.0, p.0);
    }
    println!("--");
    {
        let nums = [1, 2, 3];
        let [_, m, _] = nums;
        println!("m {} {:?}", m, nums);
        let mut v = vec![N("r0"), N("r1"), N("r2"), N("r3")];
        v.retain(|n| n.0 != "r1" && n.0 != "r3");
        println!("kept {}", v.len());
    }
    println!("end");
}
