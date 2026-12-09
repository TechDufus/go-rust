use bitflags::bitflags;

bitflags! {
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
    struct Perm: u8 {
        const READ = 0b001;
        const WRITE = 0b010;
        const EXEC = 0b100;
        const RW = Self::READ.bits() | Self::WRITE.bits();
    }
}

fn main() {
    let p = Perm::READ | Perm::EXEC;
    println!("{:?} {} {}", p, p.bits(), p.contains(Perm::READ));
    println!("{:?} {:?}", p & Perm::RW, !p);
    let mut q = Perm::empty();
    q.insert(Perm::WRITE);
    q.toggle(Perm::READ);
    println!("{:?} {} {}", q, q == Perm::RW, q.is_all());
    q.remove(Perm::WRITE);
    println!("{:?} {:?} {:?}", q, Perm::from_bits(9), Perm::from_bits_truncate(9));
    println!("{:?}", Perm::all().iter_names().map(|(n, _)| n).collect::<Vec<_>>());
    println!("{:?}", Perm::from_name("EXEC"));
}
