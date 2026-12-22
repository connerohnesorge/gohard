-- Instances, generics, generates, three-state buses and black boxes.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity leaf is
  generic (w : positive := 4; inv : boolean := false;
    init : std_logic_vector := "0");
  port (clk : in std_logic; a : in std_logic_vector(w - 1 downto 0);
    b : in std_logic := '1';
    y : out std_logic_vector(w - 1 downto 0);
    par : out std_logic);
end entity;
architecture rtl of leaf is
  signal r : std_logic_vector(w - 1 downto 0) :=
    std_logic_vector(resize(unsigned(init), w));
begin
  process (clk) begin
    if rising_edge(clk) and b = '1' then
      if inv then
        r <= not a;
      else
        r <= a;
      end if;
    end if;
  end process;
  y <= r;
  par <= xor r;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity pad is
  port (oe, o : in std_logic; i : out std_logic; p : inout std_logic);
end entity;
architecture rtl of pad is
begin
  p <= o when oe = '1' else 'Z';
  i <= p;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity hier is
  port (
    clk  : in  std_logic;
    d    : in  std_logic_vector(7 downto 0);
    sel  : in  std_logic_vector(1 downto 0);
    q    : out std_logic_vector(7 downto 0);
    p    : out std_logic_vector(2 downto 0);
    busv : out std_logic_vector(3 downto 0);
    padi : out std_logic
  );
end entity;
architecture rtl of hier is
  component leaf is
    generic (w : positive := 4; inv : boolean := false;
      init : std_logic_vector := "0");
    port (clk : in std_logic; a : in std_logic_vector(w - 1 downto 0);
      b : in std_logic := '1';
      y : out std_logic_vector(w - 1 downto 0);
      par : out std_logic);
  end component;
  signal shared_bus : std_logic_vector(3 downto 0);
  signal line : std_logic;
  signal mid  : std_logic_vector(7 downto 0);
begin
  hi : component leaf
    port map (clk => clk, a => d(7 downto 4), y => mid(7 downto 4),
      par => p(2));
  lo : entity work.leaf
    generic map (w => 4, inv => true, init => "101")
    port map (clk => clk, a(3 downto 1) => d(2 downto 0), a(0) => sel(0),
      b => sel(1) or d(7), y(3) => mid(0), y(2) => mid(1), y(1) => mid(2),
      y(0) => mid(3), par => open);
  q <= mid;

  g : for i in 0 to 1 generate
    small : if i = 0 generate
      signal t : std_logic_vector(1 downto 0);
    begin
      u : entity work.leaf generic map (w => 2)
        port map (clk, d(1 downto 0), sel(0), t, p(i));
    else generate
      p(i) <= xor d;
    end generate;
  end generate;

  shared_bus <= d(3 downto 0) when sel = "01" else (others => 'Z');
  shared_bus <= d(7 downto 4) when sel = "10" else (others => 'Z');
  busv <= shared_bus when sel = "01" or sel = "10" else "0000";

  one : entity work.pad port map (sel(0), d(0), padi, line);
  line <= d(1) when sel(0) = '0' else 'Z';
end architecture;
