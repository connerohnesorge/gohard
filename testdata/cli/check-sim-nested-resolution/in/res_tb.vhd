entity res_tb is
end entity;

architecture a of res_tb is
  type lvl is (lo, mid, hi);
  type lvl_vec is array (natural range <>) of lvl;

  function most (s : lvl_vec) return lvl is
    variable r : lvl := s(s'low);
  begin
    for i in s'range loop
      if s(i) > r then
        r := s(i);
      end if;
    end loop;
    return r;
  end function;

  function least (s : lvl_vec) return lvl is
    variable r : lvl := s(s'low);
  begin
    for i in s'range loop
      if s(i) < r then
        r := s(i);
      end if;
    end loop;
    return r;
  end function;

  -- Two array levels.
  type lvl_mat is array (natural range <>) of lvl_vec(1 to 3);
  subtype res_mat is ((most)) lvl_mat;
  signal m : res_mat(1 to 2);

  -- A resolved element in a record in an array.
  type pair is record
    p, q : lvl;
  end record;
  type pair_vec is array (natural range <>) of pair;
  subtype res_pairs is ((p most, q least)) pair_vec;
  signal r : res_pairs(1 to 2);

  -- The outer indication replaces the one of the element subtype.
  subtype high is most lvl;
  type high_vec is array (natural range <>) of high;
  subtype low_vec is (least) high_vec;
  signal o : low_vec(1 to 2);
begin
  m <= (others => (lo, mid, hi));
  r <= (others => (mid, mid));
  o <= (mid, mid);

  process
  begin
    m <= ((lo, lo, lo), (hi, hi, hi));
    r <= ((lo, lo), (hi, hi));
    o <= (lo, hi);
    wait for 1 ns;
    assert m = ((lo, mid, hi), (hi, hi, hi)) severity failure;
    assert r = ((mid, lo), (hi, mid)) severity failure;
    assert o = (lo, mid) severity failure;
    wait;
  end process;
end architecture;
