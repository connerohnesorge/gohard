-- The forms of memories, and arrays that are none.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity mems is
  port (
    clk       : in  std_ulogic;
    we, re    : in  std_ulogic;
    be        : in  std_ulogic_vector(1 downto 0);
    wa, ra    : in  std_ulogic_vector(3 downto 0);
    d         : in  std_ulogic_vector(7 downto 0);
    oldrd     : out std_ulogic_vector(7 downto 0);
    newrd     : out std_ulogic_vector(7 downto 0);
    asyncrd   : out std_ulogic_vector(7 downto 0);
    addrreg   : out std_ulogic_vector(7 downto 0);
    byterd    : out std_ulogic_vector(7 downto 0);
    romrd     : out std_ulogic_vector(7 downto 0);
    fifo      : out std_ulogic_vector(7 downto 0);
    regrd     : out std_ulogic_vector(7 downto 0);
    tdp0, tdp1 : out std_ulogic_vector(7 downto 0);
    recrd     : out std_ulogic_vector(7 downto 0)
  );
end entity;

architecture rtl of mems is
  type mem_t is array (natural range <>) of std_ulogic_vector(7 downto 0);
  type entry_t is record
    valid : std_ulogic;
    data  : std_ulogic_vector(7 downto 0);
  end record;
  type entries_t is array (0 to 15) of entry_t;

  function init return mem_t is
    variable m : mem_t(0 to 15);
  begin
    for i in m'range loop
      m(i) := std_ulogic_vector(to_unsigned(i * 13, 8));
    end loop;
    return m;
  end function;

  constant rom : mem_t(0 to 15) := init;
  signal a, b, c, s : mem_t(0 to 15) := init;
  signal r     : mem_t(15 downto 0) := init;
  signal t     : mem_t(0 to 15) := (others => x"00");
  signal ents  : entries_t := (others => ('0', x"00"));
  signal ra_q  : unsigned(3 downto 0) := x"0";
begin
  process (clk)
    variable m : mem_t(0 to 15) := init;
  begin
    if rising_edge(clk) then
      if we = '1' then
        a(to_integer(unsigned(wa))) <= d;
        m(to_integer(unsigned(wa))) := d;
      end if;
      if re = '1' then
        oldrd <= a(to_integer(unsigned(ra)));
        newrd <= m(to_integer(unsigned(ra)));
      end if;
      ra_q <= unsigned(ra);
    end if;
  end process;
  asyncrd <= a(to_integer(unsigned(ra)));
  addrreg <= a(to_integer(ra_q));

  process (clk)
  begin
    if rising_edge(clk) then
      for i in 0 to 1 loop
        if we = '1' and be(i) = '1' then
          b(to_integer(unsigned(wa)))(4 * i + 3 downto 4 * i)
            <= d(4 * i + 3 downto 4 * i);
        end if;
      end loop;
      byterd <= b(to_integer(unsigned(ra)));
      romrd <= rom(to_integer(unsigned(ra)));
    end if;
  end process;

  -- A shift register: every word moves, so it is no memory.
  process (clk)
  begin
    if rising_edge(clk) and we = '1' then
      s <= d & s(0 to 14);
    end if;
  end process;
  fifo <= s(to_integer(unsigned(ra)));

  -- One word has a reset of its own.
  process (clk)
  begin
    if rising_edge(clk) then
      if we = '1' then
        r(to_integer(unsigned(wa))) <= d;
      end if;
      if re = '1' then
        r(0) <= x"ff";
      end if;
    end if;
  end process;
  regrd <= r(to_integer(unsigned(ra)));

  -- Two write ports that exclude each other.
  process (clk)
  begin
    if rising_edge(clk) then
      if we = '1' then
        t(to_integer(unsigned(wa))) <= d;
      elsif re = '1' then
        t(to_integer(unsigned(ra))) <= not d;
      end if;
      tdp0 <= t(to_integer(unsigned(wa)));
      tdp1 <= t(to_integer(unsigned(ra)));
    end if;
  end process;

  process (clk)
    variable e : entry_t;
  begin
    if rising_edge(clk) then
      if we = '1' then
        ents(to_integer(unsigned(wa))) <= (valid => be(0), data => d);
      end if;
      e := ents(to_integer(unsigned(ra)));
      if e.valid = '1' then
        recrd <= e.data;
      else
        recrd <= (others => '0');
      end if;
    end if;
  end process;
  c <= (others => (others => '0'));
end architecture;
