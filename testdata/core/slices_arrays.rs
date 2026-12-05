fn sum(xs: &[i32]) -> i32 { xs.iter().sum() }

fn bubble_sort<T: PartialOrd>(v: &mut [T]) {
    let n = v.len();
    for i in 0..n {
        for j in 0..n - 1 - i {
            if v[j] > v[j + 1] {
                v.swap(j, j + 1);
            }
        }
    }
}

fn transpose<const N: usize>(m: [[i32; N]; N]) -> [[i32; N]; N] {
    let mut t = [[0; N]; N];
    for i in 0..N {
        for j in 0..N {
            t[j][i] = m[i][j];
        }
    }
    t
}

fn main() {
    let a = [1, 2, 3, 4, 5];
    println!("{} {}", sum(&a), sum(&a[1..4]));
    let mut v = vec![5, 2, 9, 1, 7];
    bubble_sort(&mut v);
    println!("{:?}", v);
    let mut words = ["pear", "apple", "fig"];
    bubble_sort(&mut words);
    println!("{:?}", words);
    let m = [[1, 2, 3], [4, 5, 6], [7, 8, 9]];
    println!("{:?}", transpose(m));
    let mut grid = [[0u8; 4]; 3];
    grid[2][3] = 9;
    println!("{:?}", grid);
    let (left, right) = a.split_at(2);
    println!("{:?} {:?}", left, right);
    let mut b = [3, 1, 2];
    b.sort();
    b.reverse();
    println!("{:?} {}", b, b.contains(&2));
    let total: i32 = m.iter().map(|row| row.iter().sum::<i32>()).sum();
    println!("{}", total);
    let slice = &mut v[1..3];
    slice[0] = 100;
    println!("{:?}", v);
    let found = v.iter().position(|&x| x == 100);
    println!("{:?}", found);
    let empty: &[i32] = &[];
    println!("{} {:?}", empty.is_empty(), empty.first());
    let doubled: Vec<i32> = a.iter().map(|x| x * 2).rev().collect();
    println!("{:?}", doubled);
    let arr2 = [0; 5];
    println!("{}", arr2.len());
    let mut matrix = vec![vec![0; 3]; 3];
    for i in 0..3 { matrix[i][i] = 1; }
    println!("{:?}", matrix);
    println!("{:?}", v.iter().max());
    println!("{:?}", v.binary_search(&9));
    println!("{:?}", &v[v.len() - 2..]);
}
