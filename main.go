package main

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

func main() {
	// Inicializamos el servidor web
	router := gin.Default()

	router.Use(func(c *gin.Context) {
		c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	// Creamos la carpeta temporal si no existe
	os.MkdirAll("./tmp", os.ModePerm)

	// Definimos la ruta POST para recibir los archivos
	router.POST("/api/merge", handleMergeFiles)

	fmt.Println("🚀 Servidor Go corriendo en http://localhost:8081")
	router.Run(":8081") // Escuchando en el puerto 8080
}

func handleMergeFiles(c *gin.Context) {
	// 1. Leer el formulario multipart (los archivos que sube el usuario)
	form, err := c.MultipartForm()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No se pudo leer el formulario"})
		return
	}

	// Extraemos los archivos del campo "files"
	files := form.File["files"]
	if len(files) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No enviaste ningún archivo"})
		return
	}

	tempDir, err := os.MkdirTemp("./tmp", "merge-job-*")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error creando entorno de trabajo"})
		return
	}
	defer os.RemoveAll(tempDir)

	var pdfFilesToMerge []string // Aquí guardaremos las rutas de los PDFs generados

	// 2. Procesar cada archivo recibido
	for i, file := range files {
		ext := strings.ToLower(filepath.Ext(file.Filename))
		tempPath := filepath.Join(tempDir, fmt.Sprintf("input_%d_%s", i, file.Filename))

		// Guardar archivo original en la carpeta /tmp
		if err := c.SaveUploadedFile(file, tempPath); err != nil {
			fmt.Println("Error guardando archivo:", err)
			continue
		}

		// 3. Evaluar qué hacer según la extensión
		switch ext {
		case ".pdf":
			// Ya es PDF, va directo a la lista de fusión
			pdfFilesToMerge = append(pdfFilesToMerge, tempPath)

		case ".jpg", ".jpeg", ".png":
			// Convertir Imagen a PDF usando pdfcpu
			pdfPath := filepath.Join(tempDir, fmt.Sprintf("converted_img_%d.pdf", i))
			imp := pdfcpu.DefaultImportConfig() // Configuración por defecto (A4)
			imp.PageSize = "A4"
			api.ImportImagesFile([]string{tempPath}, pdfPath, imp, nil)
			pdfFilesToMerge = append(pdfFilesToMerge, pdfPath)

		case ".docx", ".doc", ".xlsx", ".xls":
			// Mandar a Gotenberg para convertir a PDF
			pdfPath := filepath.Join(tempDir, fmt.Sprintf("converted_office_%d.pdf", i))
			err := convertToGotenberg(tempPath, pdfPath)
			if err == nil {
				pdfFilesToMerge = append(pdfFilesToMerge, pdfPath)
			} else {
				fmt.Println("❌ Error en Gotenberg:", err)
			}
		}
	}

	// 4. Unir todos los PDFs de la lista
	outputTemp := filepath.Join(tempDir, "documento_casi_listo.pdf")
	err = api.MergeCreateFile(pdfFilesToMerge, outputTemp, false, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Fallo al unir los PDFs"})
		return
	}

	// 5. Devolver el archivo final al cliente
	outputFinalA4 := filepath.Join(tempDir, "documento_final_A4.pdf")

	resizeConf, err := pdfcpu.ParseResizeConfig("form:A4", types.POINTS)
	err = api.ResizeFile(outputTemp, outputFinalA4, nil, resizeConf, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Fallo al estandarizar a A4"})
		return
	}
	c.FileAttachment(outputFinalA4, "documento_unido_A4.pdf")

	// 6. Limpieza: Eliminar todos los archivos temporales (descomenta en producción)
	// defer os.RemoveAll("./tmp")
	// defer os.MkdirAll("./tmp", os.ModePerm)
}

// Función que se comunica con Docker (Gotenberg)
func convertToGotenberg(inputPath, outputPath string) error {
	file, err := os.Open(inputPath)
	if err != nil {
		return err
	}
	defer file.Close()

	// Crear una petición HTTP tipo form-data
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, _ := writer.CreateFormFile("files", filepath.Base(inputPath))
	io.Copy(part, file)
	writer.Close()

	// Llamar al endpoint de LibreOffice en Gotenberg
	req, _ := http.NewRequest("POST", "http://localhost:3000/forms/libreoffice/convert", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Gotenberg falló con status: %d", resp.StatusCode)
	}

	// Crear el archivo PDF resultante
	outFile, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer outFile.Close()
	io.Copy(outFile, resp.Body)

	return nil
}
