# Guía de diseño para autores de `.design.json`

Cómo piensa un ingeniero humano al dibujar un esquemático, traducido a la
fuente declarativa de este compilador. El ejemplo y la spec del formato van
JUSTO ARRIBA, en esta misma respuesta; esta parte es el criterio con el que
usarlos.
Fuentes: SparkFun, KiCad KLC, IEEE 315, Altium, Horowitz & Hill, y las
lecciones de los siete circuitos canónicos del repo.

## El reparto de papeles

**Tú decides** (y eres responsable de que parezca humano): la topología en
bloques, qué componente ancla a cuál y hacia qué lado, y las orientaciones.

**La máquina dibuja** (no luches contra ella): toma tu colocación como
punto de partida, **desliza las piezas unas celdas para que las patillas que
se conectan queden a la misma altura**, gira 180° las de dos patillas que estén
al revés, mira los conectores hacia el circuito, y cablea todo con las menos
esquinas posibles. GND cuelga hacia abajo, los positivos van hacia arriba, y
las patillas de un mismo rail que están cerca comparten un cable y un símbolo.
Nunca solapa cuerpos, ni pasa un cable por encima de una patilla ajena, ni
corre dos nets por la misma línea. Dos cables sí pueden cruzarse en ángulo
recto (sin punto: no se tocan), pero lo evita si hay alternativa.

El informe dice qué piezas ha deslizado o girado. No hace falta copiarlo a la
fuente: se recalcula igual en cada compilación.

## Disposición (lo que más se nota)

0. **Dale al circuito por dónde entrar y por dónde salir.** Un conector de
   entrada a la izquierda y otro de salida a la derecha
   (`Connector_Generic:Conn_01x02`, `Conn_01x03`…), con un `value` que diga
   qué es: `"VIN 12V"`, `"AUDIO OUT"`. Sin eso, el lector no puede saber qué
   hace el circuito por muy limpio que esté el cableado — es la crítica más
   dura que ha recibido este compilador, y siete de los trece diseños de
   ejemplo la merecían. Excepciones legítimas: un circuito cerrado sobre sí
   mismo (pila + LED) y un fragmento pensado para pegarse en una hoja mayor.
   `compile_schematic` avisa cuando no hay ninguno.
1. **La señal fluye de izquierda a derecha**: entradas/fuentes a la
   izquierda, cargas/salidas a la derecha. La realimentación vuelve por la
   derecha (o por etiqueta si el lazo sería una serpiente). El conector de
   entrada suele querer `"mirror": true` para que sus pines miren al
   circuito.
2. **Alimentación arriba, GND abajo.** Los condensadores verticales con el
   pin 1 arriba hacia el rail y el pin 2 abajo hacia GND caen así solos.
3. **Un bloque = una idea funcional** (alimentación, MCU, oscilador, bus,
   salida). Usa bloques del formato para eso; `arrange` en filas cuenta la
   historia del circuito de arriba a abajo.
4. **El desacoplo vive pegado a su IC** — granja en fila junto al pin de
   alimentación, condensadores separados 4 celdas (a 3 el texto de valores
   se toca). El bulk (10u) al extremo de la granja.
5. **Cristales y cargas junto a sus pines XTAL**: cristal a 5 celdas del
   pin, condensadores de carga colgando 2-3 celdas hacia GND.
6. **Alineación o muerte**: ancla en cadena (C2 respecto a C1, C3 respecto
   a C2...) para que las filas queden perfectas por construcción.
7. **Densidad uniforme**: si un bloque queda apretado y otro vacío, reparte
   celdas — el compilador rechaza solapes, pero el "aire" lo decides tú.

## Cables y etiquetas (la firma humana)

8. **Todo va por cable.** La etiqueta solo aparece cuando un cable costaría
   más de seguir que de buscar: un rodeo enorme con muchos cruces. El
   informe cuenta cuántas quedan (`labels that connect`); en los trece
   circuitos de referencia son **cero**.
9. **Ancla cada pieza por la patilla que conecta** (`place.pin`) y en la
   dirección en que sale el cable. El compilador corrige unas celdas, no una
   disposición pensada al revés.
9b. **Respeta la dirección de salida del pin**: un pin que apunta hacia
   arriba (el + de una batería, un VCC) quiere que lo siguiente esté
   ARRIBA.
9c. **No uses `label_nets` por costumbre.** Era el remedio para un router que
   dejaba gemelas a medias; ahora solo añade etiquetas donde habría cables.
   Resérvalo para señales que van a otra hoja.
10. **Nombres semánticos** (`SDA`, `RESET_N`, `VOUT`) — jamás rellenos tipo
    `NET1`. Mayúsculas consistentes; activo-bajo con sufijo `_N`. El nombre se
    escribe sobre el cable si hay un tramo recto donde quepa sin estorbar.
10b. **Los nudos internos no llevan nombre visible**: el punto entre una
    resistencia y su LED. Nómbralos con prefijo `_` (`_ANODE`): conectan
    igual pero no se imprimen.
11b. **Masas separadas: un símbolo distinto para cada una.** KiCad nombra el
    net por el SÍMBOLO, no por la clave que tú pongas en `power_nets`. Si
    mapeas `GND` y `GND_PWR` a `power:GND`, KiCad los fusiona en un solo net
    y el aislamiento que creías tener desaparece — en un circuito con
    optoacoplador eso destruye la razón de ser del diseño. El compilador
    rechaza esa fuente, pero decide tú antes: o cada rail con su símbolo
    (`power:GNDPWR`, `power:GNDA`…), o el rail secundario fuera de
    `power_nets`, como net normal con nombre.

## Texto (menos es más)

13. En pantalla solo referencia + valor (R/C/L) o referencia + modelo (ICs,
    diodos especiales). El compilador ya oculta el resto (PWR_FLAG, campos
    técnicos); no añadas ruido tú.
14. El texto siempre horizontal — lo garantiza la pasada de texto — pero tú
    decides el AIRE: si un valor queda incrustado entre símbolos, es que
    faltan celdas entre ellos.

## Números que funcionan (ganados a base de PDFs)

| Situación | Receta |
|---|---|
| Granja de desacoplo | primera C a 8 celdas del pin VCC del IC (los cuerpos de MCU tienen media anchura ~5 celdas); resto encadenadas a **5** — a 4 el bloque `ref+valor` de cada C aterriza sobre el cuerpo de su vecina (medido: 4.55 mm² de solape por par) |
| Cristal + cargas | cristal a 5 celdas del pin XTAL; cargas 2-3 celdas hacia abajo |
| Pasivo junto a IC pequeño (555, regulador) | 6 celdas del pin (a 4, el texto del pasivo pisa los nombres de pin del IC) |
| Cadena serie (R→LED) | eslabones a 3-4 celdas, misma Y, rot 90 para que quede horizontal |
| Bloques en arrange | deja que el margen automático (4 celdas) trabaje; no compenses a mano |

## Protocolo de iteración

1. Compila. 2. Mira el PNG y el informe (el solape te da las dos refs
implicadas). 3. Toca los números de la
fuente — nunca el `.kicad_sch`. 4. Recompila. Dos o tres vueltas bastan si
las recetas de arriba son tu punto de partida.

El informe trae líneas que no hay que leer con el ojo, sino obedecer:

- `netlist:` — tiene que decir *verified*. Si dice **FAILED**, el esquema
  NO implementa la netlist que declaraste (un cable acabó en un pin ajeno,
  o un net se partió): es un error de verdad, no algo cosmético.
- `KiCad netlist:` — lo mismo, pero preguntándoselo a KiCad sobre el fichero ya
  escrito. También tiene que decir *verified*.
- `text:` — colisiones de texto que quedan. Un número alto pide más celdas
  entre los símbolos que nombra; un roce de décimas de mm² no se ve.

## Delatores de "esquema hecho por ordenador" (y su antídoto)

- Componentes sin agrupar → bloques funcionales + `arrange`.
- Etiquetas donde cabría un cable → quita `label_nets`, acerca los bloques.
- Texto pisado o vertical → más celdas entre símbolos.
- Desacoplo lejos de su IC → ancla la granja al pin, no al bloque.
- Un cable que rodea un símbolo → ese símbolo está al otro lado del que toca:
  cambia su `dir`.
