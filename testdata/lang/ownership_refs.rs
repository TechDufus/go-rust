fn push_twice(v: &mut Vec<i32>, x: i32) {
    v.push(x);
    v.push(x);
}

fn longest<'a>(a: &'a str, b: &'a str) -> &'a str {
    if a.len() >= b.len() { a } else { b }
}

struct Counter {
    n: u32,
}

impl Counter {
    fn bump(&mut self) -> &mut Self {
        self.n += 1;
        self
    }
}

fn swap_vals(a: &mut i32, b: &mut i32) {
    let t = *a;
    *a = *b;
    *b = t;
}

fn main() {
    let mut v = Vec::new();
    push_twice(&mut v, 7);
    println!("{:?}", v);
    println!("{}", longest("hello", "hi"));
    let mut c = Counter { n: 0 };
    c.bump().bump().bump();
    println!("{}", c.n);
    let (mut a, mut b) = (1, 2);
    swap_vals(&mut a, &mut b);
    println!("{} {}", a, b);
    std::mem::swap(&mut a, &mut b);
    println!("{} {}", a, b);
    let mut grid = vec![vec![0; 3]; 2];
    grid[1][2] = 5;
    for row in grid.iter_mut() {
        for cell in row.iter_mut() {
            *cell += 1;
        }
    }
    println!("{:?}", grid);
    let arr = [1, 2, 3];
    let mut arr2 = arr;
    arr2[0] = 100;
    println!("{:?} {:?}", arr, arr2);
    let s = String::from("moved");
    let t = s;
    println!("{}", t);
    let r = &t;
    let rr = &r;
    println!("{} {}", rr.len(), **rr);
    let mut nums = [5, 3, 1];
    nums.sort();
    let slice = &nums[1..];
    println!("{:?} {}", slice, slice.len());
    let mut x = 10;
    {
        let y = &mut x;
        *y += 5;
    }
    println!("{}", x);
    let mut opt = Some(3);
    if let Some(ref mut inner) = opt {
        *inner *= 10;
    }
    println!("{:?}", opt);
    let taken = opt.take();
    println!("{:?} {:?}", taken, opt);
    let mut vv = vec![1, 2, 3];
    for x in &mut vv {
        *x *= 2;
    }
    println!("{:?}", vv);
    let first = vv.first().copied();
    println!("{:?}", first);
}
