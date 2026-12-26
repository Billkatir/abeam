import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}
// The signing key lives outside the project; local.properties says where.
fun props(f: File) = Properties().apply { if (f.exists()) f.inputStream().use { load(it) } }
val signing = props(rootProject.file("local.properties")).getProperty("abeam.signing")?.let { props(File(it)) }

android {
    namespace = "app.tether.link"
    compileSdk = 36
    defaultConfig {
        applicationId = "io.github.billkatir.abeam"
        minSdk = 29
        targetSdk = 36
        versionCode = 13
        versionName = "0.13"
    }
    signingConfigs {
        if (signing?.getProperty("storeFile") != null) create("release") {
            storeFile = File(signing.getProperty("storeFile"))
            storePassword = signing.getProperty("password")
            keyAlias = "abeam"
            keyPassword = signing.getProperty("password")
        }
    }
    buildTypes {
        release {
            signingConfig = signingConfigs.findByName("release")
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}
kotlin { compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) } }
dependencies {
    // Google's own scanner screen: reads a QR code without a camera permission.
    implementation("com.google.android.gms:play-services-code-scanner:16.1.0")
}
